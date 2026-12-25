package assistant

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// The supervision watch (every superviseTick) also reads each machine's sessions once for all the supervised tasks.
func TestSuperviseWatchListsEachMachineOnce(t *testing.T) {
	s := fleetOf300(func(string, ...any) {})
	now := time.Now()
	for i := range 10 {
		putTodo(s, Todo{ID: fmt.Sprintf("v%02d", i), Title: "a task", Origin: "c1", CreatedAt: now, UpdatedAt: now,
			Supervision: &Supervision{}, Agents: []TodoAgent{{MachineID: "mac", SessionID: fmt.Sprintf("s%03d", i), LinkedAt: now}}})
	}
	d := s.devs.(*fleetDevs)
	s.superviseWatch(context.Background(), now)
	if n := d.machines["mac"].lists; n != 1 {
		t.Errorf("the machine's sessions were listed %d times for 10 supervised tasks, want 1", n)
	}
}

// fleetOf300 is a manager whose one machine lists 300 finished sessions.
func fleetOf300(logf func(string, ...any)) *Service {
	f := newFakeHub()
	d := newFleetDevs()
	d.add("mac", "Mac")
	s := New(Options{Hub: f, Logf: logf, Devices: d})
	list := make([]proto.Session, 300)
	for i := range list {
		list[i] = proto.Session{SessionID: fmt.Sprintf("s%03d", i), Cwd: "/code/app", Agent: "claude",
			Status: proto.StatusDone, PaneID: fmt.Sprintf("p%d", i), SpaceName: "app", Title: "a session", LastText: "done"}
	}
	d.setSessions("mac", list)
	return s
}

func TestHistorySweepReadsOnlyThePhysicalInventory(t *testing.T) {
	s := fleetOf300(t.Logf)
	s.hub.(*fakeHub).devices = []Device{{ID: "mac", Online: true, Reachable: true}}
	s.historySweep(t.Context(), nil)
	if got := s.devs.(*fleetDevs).machines["mac"].lists; got != 1 {
		t.Fatalf("history read %d lists, want one physical list", got)
	}
}

func TestSupervisionRereadsTheSharedMachineOnTheNextTick(t *testing.T) {
	s := fleetOf300(t.Logf)
	now := time.Now()
	for i := range 10 {
		putTodo(s, Todo{ID: fmt.Sprint(i), Title: "check", Origin: "c1", CreatedAt: now, UpdatedAt: now, Agents: []TodoAgent{{MachineID: "mac", SessionID: fmt.Sprintf("s%03d", i), LinkedAt: now}}})
	}
	d := s.devs.(*fleetDevs)
	for pass := range 2 {
		s.superviseWatch(t.Context(), now.Add(time.Duration(pass)*30*time.Second))
		if got := d.machines["mac"].lists; got != pass+1 {
			t.Fatalf("pass %d: got %d lists", pass, got)
		}
	}
}
