package rooms_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/assistant/rooms"
	"github.com/shannon0321/jarvis/server/internal/assistant/rooms/roomstest"
	w "github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/roomstore"
)

func TestSharedRoomAnchorPrecedesPagination(t *testing.T) {
	_, host, member, room := pair(t)
	who := row(t, host, room)
	id := putTask(t, host, room, w.RoomTaskAction{})
	var moves []roomstore.Line
	for range 55 {
		raw, _ := json.Marshal(w.RoomTaskAction{Op: w.RoomTaskUpdate, RoomTaskID: id, Text: "Still checking"})
		moves = append(moves, roomstore.Line{ID: roomstest.ID("line_"), Kind: w.RoomKindRoomTask, Side: who.Me, Assistant: true, Body: raw, At: who.At})
	}
	if _, err := host.Store.Receive(t.Context(), room, moves); err != nil {
		t.Fatal(err)
	}
	exchange(t, member, room)
	for _, s := range []*roomstest.Side{host, member} {
		p := s.Page(room)
		if p.More || len(p.Lines) != 2 || p.Lines[1].ID != id || p.Lines[1].RoomTask == nil || p.Lines[1].RoomTask.UpdatedSeq != 57 {
			t.Errorf("%s chat rows=%d more=%v, want event and current anchor at seq 2", s.Name, len(p.Lines), p.More)
		}
		path := "/api/v1/rooms/" + room + "/tasks/" + id
		status, _, raw := s.Route("GET", path, nil)
		var detail w.RoomTaskDetail
		if status != 200 || json.Unmarshal(raw, &detail) != nil || detail.AsOfSeq != 57 || detail.Next != 51 || !detail.More || detail.Complete || len(detail.History) != 50 {
			t.Errorf("%s detail status=%d next=%d history=%d", s.Name, status, detail.Next, len(detail.History))
			continue
		}
		status, _, raw = s.Route("GET", path+"?after=51", nil)
		if status != 200 || json.Unmarshal(raw, &detail) != nil || detail.More || !detail.Complete || len(detail.History) != 6 || detail.History[0].Seq != 52 {
			t.Errorf("exclusive history cursor: %d %s", status, raw)
		}
		if r := row(t, s, room); r.ActiveTasks != 1 || r.Unread != 0 || !r.TasksReady {
			t.Errorf("row=%+v", r)
		}
	}
}

func TestSharedRoomListCursorAndRevision(t *testing.T) {
	_, a, _, room := pair(t)
	who := row(t, a, room)
	var batch []roomstore.Line
	for range 52 {
		id := roomstest.ID("line_")
		raw, _ := json.Marshal(w.RoomTaskAction{Op: "create", RoomTaskID: id, Title: "Same", Goal: "Test", Acceptance: "Pass", Text: "Start"})
		batch = append(batch, roomstore.Line{ID: id, Side: who.Me, Assistant: true, Kind: "room_task", Body: raw, At: who.At})
	}
	if _, err := a.Store.Receive(t.Context(), room, batch); err != nil {
		t.Fatal(err)
	}
	path := "/api/v1/rooms/" + room + "/tasks?filter=active"
	status, _, raw := a.Route("GET", path, nil)
	var page w.RoomTaskList
	if status != 200 || json.Unmarshal(raw, &page) != nil || page.AsOfSeq != 53 || !page.More || page.Next != 4 || len(page.Tasks) != 50 || page.Tasks[0].UpdatedSeq != 53 {
		t.Fatalf("first page %d %d %d", status, page.Next, len(page.Tasks))
	}
	path += "&before=4&as_of_seq=53"
	status, _, raw = a.Route("GET", path, nil)
	if status != 200 || json.Unmarshal(raw, &page) != nil || !page.Complete || len(page.Tasks) != 2 || page.Tasks[1].UpdatedSeq != 2 {
		t.Fatalf("second page %d %s", status, raw)
	}
	move(t, a, room, page.Tasks[1], "cancel", "No longer needed")
	if status, code, _ := a.Route("GET", path, nil); status != 409 || code != w.CodeRoomTaskConflict {
		t.Fatal(status, code)
	}
	if recent, err := a.Domain.TaskList(t.Context(), room, "recent", 0); err != nil || len(recent.Tasks) != 1 || recent.Tasks[0].State != "cancelled" {
		t.Fatal(recent, err)
	}
}

func TestSharedRoomStopIsLocalAndFollowsVerifiedAnswers(t *testing.T) {
	n, a, b, room := pair(t)
	ctx := t.Context()
	send := func(s *roomstest.Side, text, answer string) string {
		out, err := s.Domain.Send(ctx, rooms.Say{Room: room, Text: text, Outcome: "message", Answers: answer})
		if err != nil {
			t.Fatal(err)
		}
		n.Sync()
		return out.Line
	}
	first := send(a, "@Kira check", "")
	second := send(b, "@Friday check", first)
	third := send(a, "@Kira  check", second)
	do := func(room, id, op string) int {
		status, _, _ := b.Route("POST", "/api/v1/rooms/"+room+"/lines/"+id, w.RoomLineDo{Do: op})
		return status
	}
	if do(room, second, "stop_exchange") != 404 || do(room, third, "stop_exchange") != 200 {
		t.Fatal("local call check")
	}
	n.Sync()
	if l := b.Lines(room)[3]; l.ExchangeStopped == nil || !*l.ExchangeStopped || !l.ExchangeRepeated {
		t.Fatalf("unmarked repeat: %+v", l)
	}
	if l, _, _ := a.Store.Line(ctx, first); l.Stopped {
		t.Fatal("stop crossed link")
	}
	b.Start()
	if do(room, third, "resume_exchange") != 409 {
		t.Fatal("capability bypass")
	}
	n.Sync()
	if _, err := b.Domain.Send(ctx, rooms.Say{Room: room, Text: "Reply", Answers: third}); rooms.CodeOf(err) != w.CodeRoomTaskConflict {
		t.Fatalf("restarted reply: %v", err)
	}
	send(a, "@Kira check", "")
	if stopped := b.Lines(room)[4].ExchangeStopped; stopped == nil || *stopped {
		t.Fatal("unrelated chain stopped")
	}
	if do(room, third, "resume_exchange") != 200 {
		t.Fatal("resume failed")
	}
	if stopped := b.Lines(room)[3].ExchangeStopped; stopped == nil || *stopped {
		t.Fatal("resume")
	}
	id := openShared(t, a, room, "@Kira take this").Line
	n.Sync()
	if do(room, id, "stop_exchange") != 200 {
		t.Fatal("task stop")
	}
	if got := b.Lines(room)[5].RoomTask; got.ExchangeLineID != id || !got.ExchangeStopped {
		t.Fatalf("stop missing: %+v", got)
	}
	if do(room, id, "resume_exchange") != 200 {
		t.Fatal("task resume")
	}
	other := n.Connect(b, n.Side("Carol", "Otto"))
	if do(other, id, "stop_exchange") != 404 {
		t.Fatal("cross-room stop")
	}
}

func TestSharedRoomIncompletePrefixDoesNotProveAbsence(t *testing.T) {
	_, a, b, room := pair(t)
	ctx := t.Context()
	id := putTask(t, a, room, w.RoomTaskAction{})
	putTask(t, a, room, w.RoomTaskAction{Op: "update", RoomTaskID: id, Text: "Evidence"})
	lines, err := a.Store.After(ctx, room, 1, 2)
	if err != nil || len(lines) != 2 {
		t.Fatal(lines, err)
	}
	me := row(t, b, room).Me
	if _, err = b.Store.Follow(ctx, room, me, lines[1:]); err != nil {
		t.Fatal(err)
	}
	b.Start()
	partial, err := b.Domain.TaskList(ctx, room, "active", 0)
	if err != nil || partial.Complete || partial.AsOfSeq != 1 || len(partial.Tasks) != 0 {
		t.Fatal(partial, err)
	}
	if _, err = b.Store.Follow(ctx, room, me, lines); err != nil {
		t.Fatal(err)
	}
	whole, err := b.Domain.TaskList(ctx, room, "active", 0)
	if err != nil || !whole.Complete || whole.AsOfSeq != 3 || len(whole.Tasks) != 1 || whole.Tasks[0].UpdatedSeq != 3 {
		t.Fatal(whole, err)
	}
}

func TestSharedRoomFirstCallHasExplicitStopState(t *testing.T) {
	n, a, b, room := pair(t)
	if _, err := a.Domain.Send(t.Context(), rooms.Say{Room: room, Text: "@Kira verify", Outcome: "message"}); err != nil {
		t.Fatal(err)
	}
	n.Sync()
	for _, s := range []*roomstest.Side{a, b} {
		status, _, raw := s.Route("GET", "/api/v1/rooms/"+room+"/lines", nil)
		var page struct {
			Lines []struct {
				Stopped *bool `json:"exchange_stopped"`
			} `json:"lines"`
		}
		if status != 200 || json.Unmarshal(raw, &page) != nil || len(page.Lines) != 2 {
			t.Fatalf("%d %s", status, raw)
		}
		stopped := page.Lines[1].Stopped
		if page.Lines[0].Stopped != nil || (stopped != nil) != (s == b) || stopped != nil && *stopped {
			t.Fatalf("%s: expected false only on the recipient's call, got %s", s.Name, raw)
		}
	}
}

func TestSharedRoomProposalOriginAndReservationsStayLocal(t *testing.T) {
	n, a, b, room := pair(t)
	ctx := t.Context()
	const origin = "private-origin"
	out, err := b.Domain.Send(ctx, rooms.Say{Room: room, Session: origin, Text: "Check", Task: &w.RoomTaskInput{Op: "create", Title: "Check", Goal: "Test", Acceptance: "Pass"}})
	if err != nil {
		t.Fatal(err)
	}
	id := out.Line
	todos := []string{"planned", "abandoned"}
	if err = b.Domain.BindTasks(ctx, room, id, todos); err != nil {
		t.Fatal(err)
	}
	if err = b.Domain.Task(ctx, rooms.Card{Room: room, Todo: "planned", Title: "Verify", State: "working"}); err != nil {
		t.Fatal(err)
	}
	if err = b.Store.DropReservations(ctx, room, id, todos); err != nil {
		t.Fatal(err)
	}
	if steps, err := b.Store.LocalSteps(ctx, room); err != nil || len(steps) != 1 {
		t.Fatal(steps, err)
	}
	if joins, err := b.Store.PendingJoins(ctx, room); err != nil || len(joins) != 0 {
		t.Fatal(joins, err)
	}
	// Hold the member's turn across numbering so the private receipt is
	// observable before reconciliation consumes it.
	var turns []func()
	b.Configure = func(d *rooms.Dependencies) {
		d.Spawn = func(fn func()) { turns = append(turns, fn) }
	}
	b.Start()
	n.Sync()
	if joins, err := b.Store.PendingJoins(ctx, room); err != nil || len(joins) != 1 || joins[0] != id {
		t.Fatal(joins, err)
	}
	me := row(t, b, room).Me
	proposals, err := b.Store.UnsettledProposals(ctx, room, me)
	if err != nil || len(proposals) != 1 || proposals[0].ID != id || proposals[0].Origin != origin {
		t.Fatal(proposals, err)
	}
	if peer, ok, err := a.Store.Line(ctx, id); err != nil || !ok || peer.Origin != "" || strings.Contains(strings.Join(n.Wire, " "), origin) {
		t.Fatal("origin left this installation", err)
	}
	for _, turn := range turns {
		turn()
	}
	if proposals, err = b.Store.UnsettledProposals(ctx, room, me); err != nil || len(proposals) != 0 {
		t.Fatal(proposals, err)
	}
}
