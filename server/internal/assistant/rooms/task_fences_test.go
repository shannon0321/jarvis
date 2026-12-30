package rooms_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/assistant/rooms"
	"github.com/shannon0321/jarvis/server/internal/assistant/rooms/roomstest"
	w "github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/roomstore"
)

func TestSharedRoomRejectedCreateKeepsWorkerPrivate(t *testing.T) {
	p := five(t)
	ctx := t.Context()
	id := openShared(t, p.bob, p.group, "@Otto check").Line
	if err := p.bob.Domain.BindTasks(ctx, p.group, id, []string{"local"}); err != nil {
		t.Fatal(err)
	}
	if err := p.bob.Domain.Task(ctx, rooms.Card{Room: p.group, Todo: "local", Title: "Held label", State: "working"}); err != nil {
		t.Fatal(err)
	}
	p.bob.Off = true
	p.carol.Leave(p.group)
	p.n.Sync()
	p.bob.Off = false
	p.n.Sync()
	if strings.Contains(strings.Join(p.n.Wire, " "), "Held label") {
		t.Fatal("rejected create released its step")
	}
	if _, err := p.bob.Domain.TaskVerdict(ctx, p.group, id); rooms.CodeOf(err) != w.CodeRoomTaskConflict {
		t.Fatal(err)
	}
	path := "/api/v1/rooms/" + p.group + "/tasks/" + id
	if status, code, raw := p.bob.Route("GET", path, nil); status != 409 || code != w.CodeRoomTaskConflict || !strings.Contains(string(raw), `"sync_status":"failed"`) {
		t.Fatalf("no local verdict: %d %s", status, raw)
	}
	if status, _, _ := p.alice.Route("GET", path, nil); status != 404 {
		t.Fatalf("shared a rejected proposal: %d", status)
	}
}

func TestSharedRoomRestartHoldsHostAndEarlyWithdrawal(t *testing.T) {
	n, a, b, room := pair(t)
	ctx := t.Context()
	id := openShared(t, a, room, "Check").Line
	if err := a.Domain.BindTasks(ctx, room, id, []string{"one", "two"}); err != nil {
		t.Fatal(err)
	}
	n.Sync()
	a.Configure = func(d *rooms.Dependencies) {
		d.CheckResult = func(todo string) string {
			if todo != "ordinary" {
				t.Fatalf("bound step returned as a private check: %s", todo)
			}
			return "Check result"
		}
	}
	a.Start()
	card := func(todo, state string) {
		t.Helper()
		if err := a.Domain.Task(ctx, rooms.Card{Room: room, Todo: todo, Title: "Check", State: state, Call: "private"}); err != nil {
			t.Fatal(err)
		}
	}
	card("one", "gone")
	card("one", "done")
	card("two", "working")
	card("two", "done")
	if got := snapshot(t, a, room, id); got.UpdatedSeq != 2 || len(got.Steps) != 0 {
		t.Fatalf("unconfirmed: %+v", got)
	}
	if cards, err := a.Store.Cards(ctx, room); err != nil || len(cards) != 0 {
		t.Fatal(cards, err)
	}
	card("ordinary", "working")
	if cards, err := a.Store.Cards(ctx, room); err != nil || len(cards) != 1 || cards[0].Seq != 3 {
		t.Fatal(cards, err)
	}
	n.Sync()
	if task := snapshot(t, b, room, id); task.UpdatedSeq != 5 || len(task.Steps) != 1 || task.Steps[0].Version != 2 || task.Steps[0].State != "done" {
		t.Fatalf("after negotiation: %+v", task)
	}
}

type stopAtWrite struct {
	rooms.Store
	stop func()
}

func (s stopAtWrite) Write(ctx context.Context, l roomstore.Line, number bool) (roomstore.Line, bool, error) {
	if l.Kind == w.RoomKindSaid && l.Assistant {
		s.stop()
	}
	return s.Store.Write(ctx, l, number)
}

func TestSharedRoomStopWinsAtWrite(t *testing.T) {
	n, a, b, room := pair(t)
	ctx := t.Context()
	call, err := a.Domain.Send(ctx, rooms.Say{Room: room, Text: "@Kira check", Outcome: "message"})
	if err != nil {
		t.Fatal(err)
	}
	n.Sync()
	b.Configure = func(d *rooms.Dependencies) {
		d.Store = func() rooms.Store {
			return stopAtWrite{b.Store, func() {
				status, _, _ := b.Route("POST", "/api/v1/rooms/"+room+"/lines/"+call.Line, w.RoomLineDo{Do: "stop_exchange"})
				if status != 200 {
					t.Fatalf("stop: %d", status)
				}
			}}
		}
	}
	b.Start()
	n.Sync()
	if _, err = b.Domain.Send(ctx, rooms.Say{Room: room, Text: "Late reply", Answers: call.Line, Outcome: "conclusion"}); rooms.CodeOf(err) != w.CodeRoomTaskConflict {
		t.Fatalf("write escaped stop: %v", err)
	}
	if len(b.Lines(room)) != 2 {
		t.Fatal("reply persisted")
	}
}

func TestSharedRoomMismatchedAddressAndOpaqueHistory(t *testing.T) {
	n, a, b, room := pair(t)
	ctx := t.Context()
	id := openShared(t, a, room, "Start").Line
	n.Sync()
	putTask(t, a, room, w.RoomTaskAction{Op: "handoff", RoomTaskID: id, IfRev: 2, Text: "@Missing check", To: &w.RoomTaskActor{Kind: "assistant", Side: row(t, b, room).Me}})
	n.Sync()
	if task := b.Lines(room)[1].RoomTask; task.State != "waiting_peer" || task.SyncStatus != "failed" || task.DeliveryError == "" || task.ExchangeLineID != "" {
		t.Fatalf("missing delivery error: %+v", task)
	}
	raw, _ := json.Marshal(w.RoomTaskAction{Op: "step", RoomTaskID: id})
	if _, _, err := a.Store.Write(ctx, roomstore.Line{Room: room, ID: roomstest.ID("line_"), Side: row(t, a, room).Me, Assistant: true, Kind: "room_task", At: row(t, a, room).At, Body: raw}, true); err != nil {
		t.Fatal(err)
	}
	a.Start()
	if got := snapshot(t, a, room, id); got.UpdatedSeq != 3 || len(got.Steps) != 0 || row(t, a, room).ActiveTasks != 1 {
		t.Fatal(got)
	}
}
