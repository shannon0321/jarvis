package assistant

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestAssistantViewSelectsBeforeDecorating(t *testing.T) {
	f := newFakeHub()
	f.hello.Assistant.MachineID = "box"
	f.hello.Assistant.Machines = []string{"box"}
	f.devices = []Device{{ID: "box", Home: "/home/u"}}
	d := newFleetDevs()
	d.add("box", "Computer")
	st := newFleetMem()
	s := New(Options{Hub: f, Devices: d, Store: func() Store { return st }})
	list := []proto.Session{
		{SessionID: "main", Cwd: "/home/u/.persona/assistant", Status: proto.StatusWorking},
		{SessionID: "archived", Cwd: "/home/u/.persona/assistant", Status: proto.StatusDone},
		{SessionID: "health", Cwd: "/home/u/.persona/tracks/qa-private", Status: proto.StatusDone},
		{SessionID: "coding", Cwd: "/code/example", Status: proto.StatusWorking},
		{SessionID: "pane", Cwd: "/home/u/.persona/assistant", PaneID: "pane-1", Status: proto.StatusDone},
	}
	d.setSessions("box", list)
	s.fleet.rep.sessions = map[string]SessionView{
		"main":     {Title: "Persona", Origin: "app"},
		"archived": {Title: "Archived conversation", Archived: true},
	}
	key := [2]string{"box", "coding"}
	s.fleet.hooked = map[[2]string]bool{key: true}
	// Populate all marks first, as a regular inventory publication would.
	full, err := s.sessions(context.Background(), "box")
	if err != nil {
		t.Fatal(err)
	}
	mark := s.fleet.stateSince[key]
	for _, tc := range []struct {
		space    string
		archived bool
		count    int
	}{{"", false, 1}, {"", true, 2}, {testSpace, false, 1}} {
		want := []proto.Session{}
		for _, row := range full {
			if row.Assistant && spaceOf(row) == tc.space && (tc.archived || !row.Archived) {
				want = append(want, row)
			}
		}
		got := s.view(context.Background(), tc.archived, tc.space).Conversations
		// Compare wire values: legacy JSON normalizes nil/empty and UTC timestamps.
		gotJSON, _ := json.Marshal(got)
		wantJSON, _ := json.Marshal(want)
		if string(gotJSON) != string(wantJSON) || len(got) != tc.count {
			t.Fatalf("space=%q archived=%v: got %s, want %s", tc.space, tc.archived, gotJSON, wantJSON)
		}
		if !reflect.DeepEqual(s.fleet.stateSince[key], mark) || !s.fleet.hooked[key] {
			t.Fatal("a Persona-only read removed a coding session's state or hook flag")
		}
	}
	// Requests must not mutate the device layer's shared session values.
	if list[0].Title != "" || list[0].Assistant {
		t.Fatal("view decorated the source inventory in place")
	}
}

func TestPartialStateMarksKeepOtherSessions(t *testing.T) {
	s := &Service{}
	start := time.Now()
	s.markStates("box", []proto.Session{{SessionID: "coding", State: proto.StateWorking}}, start)
	key := [2]string{"box", "coding"}
	s.fleet.hooked = map[[2]string]bool{key: true}
	rows := []proto.Session{{SessionID: "main", State: proto.StateWorking}}
	s.fillStateMarks("box", rows, start.Add(time.Minute), false)
	if !s.fleet.stateSince[key].at.Equal(start) || !s.fleet.hooked[key] || !rows[0].StateSince.Equal(start.Add(time.Minute)) {
		t.Fatal("partial decoration lost state continuity")
	}
	s.markStates("box", rows, start.Add(2*time.Minute))
	if _, ok := s.fleet.stateSince[key]; ok || s.fleet.hooked[key] {
		t.Fatal("complete inventories must still forget removed sessions")
	}
}
