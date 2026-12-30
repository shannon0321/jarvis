package rooms_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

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
	author := row(t, p.bob, p.group).Me
	for _, s := range p.all() {
		lines := s.Lines(p.group)
		if len(lines) != 2 || lines[1].ID != id || lines[1].RoomTask == nil || len(lines[1].RoomTask.Steps) != 1 {
			t.Fatalf("%s: expected one goal with its step %+v", s.Name, lines)
		}
		if got := lines[1].RoomTask.Steps[0]; got.Side != author || got.RoomTaskStep != *step || got.UpdatedSeq != 3 {
			t.Fatalf("%s: bad projected step %+v", s.Name, got)
		}
		page, err := s.Domain.TaskDetail(t.Context(), p.group, id, 0)
		if err != nil || !page.Complete || len(page.History) != 2 || page.History[0].ID != id ||
			page.History[1].ID != move || page.History[1].Side != author || page.History[1].Seq != 3 {
			t.Fatalf("%s: unexpected group history %+v %v", s.Name, page, err)
		}
		var a assistantwire.RoomTaskAction
		if json.Unmarshal(page.History[1].Body, &a) != nil || a.Step == nil || *a.Step != *step || a.RoomTaskID != id {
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
	for i := 1; i < assistantwire.RoomCallLines; i++ {
		putTask(t, member, room, assistantwire.RoomTaskAction{Op: "update", RoomTaskID: id, Text: "Checking"})
	}
	if _, err := member.Domain.Send(t.Context(), rooms.Say{Room: room, Text: "Still here"}); err != nil {
		t.Fatal(err)
	}
	n.Sync()
	if lines := host.Lines(room); len(lines) != 2 || lines[1].Kind != "said" {
		t.Fatal("pending work blocked ordinary chat")
	}
	n.Tamper = nil
	n.Sync()
	if line, found, err := host.Store.Line(t.Context(), id); err != nil || !found || line.Seq != 3 {
		t.Fatal("did not resume original action")
	}
}

func TestRoomTaskCoverage(t *testing.T) {
	n, host, member, room := pair(t)
	id := putTask(t, host, room, assistantwire.RoomTaskAction{})
	if _, err := host.Domain.Send(t.Context(), rooms.Say{Room: room, Text: "Still here"}); err != nil {
		t.Fatal(err)
	}
	// The same host history is read first by a legacy client, then by a restarted capable one.
	n.Tamper = func(answer bool, s *assistantwire.RoomSync) {
		if !answer {
			s.RoomTasksV1 = false
		}
	}
	exchange(t, member, room)
	if lines := member.Lines(room); len(lines) != 2 || lines[1].Seq != 3 || lines[1].Kind != "said" {
		t.Fatalf("ordinary chat stalled: %+v", lines)
	}
	member.Start()
	n.Tamper = func(answer bool, s *assistantwire.RoomSync) {
		if !answer && s.Rooms[0].Have != 1 {
			t.Errorf("acknowledged missing history through %d", s.Rooms[0].Have)
		}
	}
	exchange(t, member, room)
	n.Tamper = nil
	if lines := member.Lines(room); len(lines) != 3 || lines[1].ID != id || lines[2].Seq != 3 {
		t.Fatalf("did not fill the gap: %+v", lines)
	}
}

func TestRoomTaskWaitingLegacyRequest(t *testing.T) {
	n, host, member, room := pair(t)
	request := assistantwire.RoomSync{V: 1, Key: keyOf(t, n, member, room), Agreed: true, Groups: true, Rooms: []assistantwire.RoomFrame{{ID: room, Have: 1}}}
	if _, err := host.Domain.Sync(t.Context(), room, request); err != nil {
		t.Fatal(err)
	}
	request.Wait = assistantwire.RoomWaitMax
	armed := n.Clock.Armed()
	reply := make(chan assistantwire.RoomSync, 1)
	go func() {
		out, err := host.Domain.Sync(t.Context(), room, request)
		if err != nil {
			t.Error(err)
		}
		reply <- out
	}()
	select {
	case <-armed:
	case <-reply:
		t.Fatal("legacy call did not wait")
	}
	putTask(t, host, room, assistantwire.RoomTaskAction{})
	exchange(t, member, room)
	n.Clock.Advance(assistantwire.RoomWaitMax * time.Second)
	out := <-reply
	if len(out.Rooms) != 1 || out.Rooms[0].TasksReady || len(out.Rooms[0].Lines) > 0 {
		t.Fatal("a later request upgraded the legacy reply")
	}
}

func TestRoomTaskLegacyHostHistory(t *testing.T) {
	n, host, member, room := pair(t)
	id := putTask(t, host, room, assistantwire.RoomTaskAction{})
	if _, err := host.Domain.Send(t.Context(), rooms.Say{Room: room, Text: "Still here"}); err != nil {
		t.Fatal(err)
	}
	var have int64
	n.Tamper = func(answer bool, s *assistantwire.RoomSync) {
		if answer {
			// The old host forwards unknown numbered lines without a capability.
			s.RoomTasksV1 = false
			s.Rooms[0].TasksReady = false
		} else {
			have = s.Rooms[0].Have
		}
	}
	exchange(t, member, room)
	taskReady(t, member, room, false)
	exchange(t, member, room)
	if lines := member.Lines(room); have != 3 || len(lines) != 3 || lines[1].ID != id || lines[2].Kind != "said" {
		t.Fatalf("replayed history through %d: %+v", have, lines)
	}
}
