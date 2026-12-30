package rooms

import (
	"bytes"
	"testing"

	w "github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/roomstore"
)

func TestSharedRoomOwnerMetadataNeverCrosses(t *testing.T) {
	t.Parallel()
	line := roomstore.Line{
		ID: "line_000000000000000000000002", Assistant: true, Kind: w.RoomKindRoomTask,
		Stopped: true, Repeated: true, Task: &w.RoomTaskSummary{DeliveryError: "private-error"},
		Body: []byte(`{"op":"step","room_task_id":"line_000000000000000000000001","step":{"step_id":"card_000000000000000000000001","version":1,"public_title":"Check","state":"working","local_todo_id":"private-work"}}`),
	}
	public, ok := publicLine(line, true, false, func(string) string { return "" })
	if !ok || bytes.Contains(public.Body, []byte("private")) || bytes.Contains(public.Body, []byte("local_todo_id")) {
		t.Fatalf("public step: %s", public.Body)
	}
	inbound, ok := theirBody(w.RoomLine{ID: line.ID, Kind: line.Kind, Assistant: true, Body: line.Body})
	if !ok || !bytes.Equal(inbound, public.Body) {
		t.Fatalf("ingress step: %s", inbound)
	}
}
