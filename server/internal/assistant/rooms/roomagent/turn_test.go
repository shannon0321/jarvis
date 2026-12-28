package roomagent_test

import (
	"context"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/assistant/rooms"
	"github.com/shannon0321/jarvis/server/internal/assistant/rooms/roomagent"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

type noLines struct{ roomagent.Rooms }

func (noLines) Read(context.Context, string, int64) (rooms.Page, error) { return rooms.Page{}, nil }

type noTodos struct{ roomagent.Todos }

func (noTodos) Waiting(context.Context, string) []roomagent.Waiting { return nil }

type opened struct{ ids []string }

func (o *opened) Look(context.Context, string) roomagent.Seen { return roomagent.Seen{} }

func (o *opened) Start(_ context.Context, id string, _ roomagent.Message) (string, error) {
	o.ids = append(o.ids, id)
	return id, nil
}

func (o *opened) Send(context.Context, string, roomagent.Message) error { return nil }

func (o *opened) Row(context.Context, string) (proto.Session, bool) { return proto.Session{}, false }

// Both installations have the chat under one id; each gives its conversation an id of its own, the same at a retry.
func TestEachSideOfAChatOpensItsOwnConversation(t *testing.T) {
	conversations := &opened{}
	d := roomagent.New(roomagent.Dependencies{Rooms: func() roomagent.Rooms { return noLines{} }, Conversations: conversations,
		Todos: noTodos{}})
	for _, side := range []string{"side_a", "side_b", "side_a"} {
		room := rooms.Room{ID: "room_x", Me: assistantwire.RoomPerson{Side: side}}
		if _, err := d.Tell(t.Context(), rooms.Turn{Room: room, OnceID: "room:room_x:0-0"}); err != nil {
			t.Fatal(err)
		}
	}
	if ids := conversations.ids; len(ids) != 3 || ids[0] == ids[1] || ids[0] != ids[2] {
		t.Fatalf("ids %v", ids)
	}
}
