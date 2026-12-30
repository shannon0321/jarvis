package rooms_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/assistant/rooms"
	"github.com/shannon0321/jarvis/server/internal/assistant/rooms/roomstest"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/roomstore"
)

func taskReady(t *testing.T, s *roomstest.Side, room string, want bool) {
	t.Helper()
	r, found, err := s.Store.Room(t.Context(), room)
	if err != nil || !found {
		t.Fatalf("room: %v", err)
	}
	if got := s.Domain.TasksReady(r, row(t, s, room).Me); got != want {
		t.Fatalf("%s readiness = %t, want %t", s.Name, got, want)
	}
}

// Write public facts at the store boundary without depending on the task planner.
func putTask(t *testing.T, s *roomstest.Side, room string, a assistantwire.RoomTaskAction) string {
	t.Helper()
	who := row(t, s, room)
	id := roomstest.ID("line_")
	if a.Op == "" {
		a = assistantwire.RoomTaskAction{Op: assistantwire.RoomTaskCreate, RoomTaskID: id, Title: "Release", Goal: "Verify rollout", Acceptance: "Tests pass", Text: "Run the checks"}
	}
	raw, err := json.Marshal(a)
	if err != nil {
		t.Fatal(err)
	}
	_, added, err := s.Store.Write(t.Context(), roomstore.Line{Room: room, ID: id, Side: who.Me, Kind: assistantwire.RoomKindRoomTask, Assistant: true, At: who.At, Body: raw, Todo: "private-todo"}, who.Host == who.Me)
	if !added || err != nil {
		t.Fatalf("write: %v", err)
	}
	return id
}

func TestRoomTaskPair(t *testing.T) {
	n, host, member, room := pair(t)
	for _, s := range []*roomstest.Side{host, member} {
		taskReady(t, s, room, true)
		before := len(host.Lines(room))
		id := putTask(t, s, room, assistantwire.RoomTaskAction{})
		n.Lose = func() (bool, bool) { return false, true }
		if _, err := member.Exchange(room); err == nil {
			t.Fatal("expected lost response")
		}
		n.Lose = nil
		n.Sync()
		for _, peer := range []*roomstest.Side{host, member} {
			lines := peer.Lines(room)
			if len(lines) != before+1 {
				t.Fatalf("%s: %d lines after retry", peer.Name, len(lines))
			}
			l := lines[before]
			var a assistantwire.RoomTaskAction
			if l.ID != id || l.Seq != int64(before+1) || l.Side != row(t, s, room).Me || json.Unmarshal(l.Body, &a) != nil || a.RoomTaskID != id || a.Goal != "Verify rollout" {
				t.Fatalf("misnumbered task: %+v", l)
			}
			if peer != s && l.TodoID != "" {
				t.Fatal("private to-do crossed")
			}
		}
	}
	if strings.Contains(strings.Join(n.Wire, " "), "private-todo") {
		t.Fatal("private binding left writer")
	}
	member.Start()
	taskReady(t, member, room, false)
	exchange(t, member, room)
	taskReady(t, member, room, true)
}

func TestRoomTaskGroup(t *testing.T) {
	p := five(t)
	for _, s := range p.all() {
		taskReady(t, s, p.group, true)
	}
	id := putTask(t, p.dan, p.group, assistantwire.RoomTaskAction{})
	p.n.Sync()
	step := &assistantwire.RoomTaskStep{StepID: roomstest.ID("card_"), PublicTitle: "Run checks", State: assistantwire.RoomCardWorking, Version: 1}
	move := putTask(t, p.bob, p.group, assistantwire.RoomTaskAction{Op: assistantwire.RoomTaskStepOp, RoomTaskID: id, Step: step})
	p.n.Sync()
	for _, s := range p.all() {
		lines := s.Lines(p.group)
		if len(lines) != 3 || lines[1].ID != id || lines[2].ID != move || lines[2].Side != row(t, p.bob, p.group).Me {
			t.Fatalf("%s: unexpected group history %+v", s.Name, lines)
		}
		var a assistantwire.RoomTaskAction
		if json.Unmarshal(lines[2].Body, &a) != nil || a.Step == nil || *a.Step != *step || a.RoomTaskID != id {
			t.Fatalf("%s: bad step %+v", s.Name, a)
		}
	}
	if strings.Contains(strings.Join(p.n.Wire, " "), "private-todo") {
		t.Fatal("binding escaped via group")
	}
	p.n.Tamper = func(answer bool, s *assistantwire.RoomSync) {
		if !answer && len(s.Rooms) > 0 && s.Rooms[0].ID == p.links[p.bob] {
			s.RoomTasksV1 = false
		}
	}
	p.n.Sync()
	for _, s := range p.all() {
		taskReady(t, s, p.group, false)
	}
	taskReady(t, p.carol, p.links[p.carol], true)
	p.n.Tamper = nil
	p.n.Sync()
	for _, s := range p.all() {
		taskReady(t, s, p.group, true)
	}
}

func TestRoomTaskLegacy(t *testing.T) {
	n, host, member, room := pair(t)
	n.Tamper = func(answer bool, s *assistantwire.RoomSync) {
		if !answer {
			s.RoomTasksV1 = false
		}
		for _, f := range s.Rooms {
			if answer && f.TasksReady {
				t.Error("legacy link marked ready")
			}
			for _, l := range f.Lines {
				if l.Kind == assistantwire.RoomKindRoomTask {
					t.Fatal("task crossed unsupported link")
				}
			}
		}
	}
	exchange(t, member, room)
	taskReady(t, host, room, false)
	taskReady(t, member, room, false)
	id := putTask(t, member, room, assistantwire.RoomTaskAction{})
	if _, err := member.Domain.Send(t.Context(), rooms.Say{Room: room, Text: "Still here"}); err != nil {
		t.Fatal(err)
	}
	n.Sync()
	if lines := host.Lines(room); len(lines) != 2 || lines[1].Kind != "said" {
		t.Fatal("pending work blocked ordinary chat")
	}
	n.Tamper = nil
	n.Sync()
	if lines := host.Lines(room); len(lines) != 3 || lines[2].ID != id {
		t.Fatal("did not resume original action")
	}
}
