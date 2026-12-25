package fleettext

import (
	"errors"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func working(id string) proto.Session {
	return proto.Session{SessionID: id, State: proto.StateWorking, Status: proto.StatusWorking}
}

// The node says which of its processes drives each session (proto.Session.ControllerDriven, RunnerDriven,
// RunnerStale); a machine's row counts by it.
func TestApplyNodeStateSplitsBlockingFromDraining(t *testing.T) {
	yes, no := true, false
	headless, start := working("headless"), proto.Session{SessionID: "start", Starting: true}
	headless.ControllerDriven, start.ControllerDriven = true, true
	runner, staleRunner, pane := working("runner"), working("stale"), working("pane")
	runner.RunnerDriven = true
	staleRunner.RunnerDriven, staleRunner.RunnerStale = true, true
	pane.Host = proto.EngineHerdr
	idleRunner := proto.Session{SessionID: "idle", State: proto.StateIdle, Status: proto.StatusIdle, RunnerDriven: true, RunnerStale: true}

	cases := []struct {
		name               string
		outdated           *bool
		list               []proto.Session
		blocking, draining int
	}{
		// An externalized runner at work holds nothing back: the controller of its build activates over it.
		{"busy current runner", &no, []proto.Session{runner, pane}, 0, 0},
		// Under an outdated controller, its build's runner finishes its turn on the old build: draining, not blocking.
		{"busy runner of an outdated controller", &yes, []proto.Session{runner, pane}, 0, 1},
		// What the outdated controller drives itself holds its activation back; a terminal Agent does not.
		{"host sessions hold an outdated controller", &yes, []proto.Session{headless, start, pane}, 2, 0},
		// The controller is current already, while an old build's runner still finishes a turn.
		{"current controller, stale runner draining", &no, []proto.Session{headless, staleRunner, idleRunner, runner}, 0, 1},
		// Not confirmed outdated: only what the node itself knows is stale drains.
		{"unconfirmed controller", nil, []proto.Session{headless, staleRunner, runner}, 0, 1},
	}
	for _, c := range cases {
		var row MachineFacts
		ApplyNodeState(&row, true, true, c.outdated, c.list, nil, nil)
		if row.BlockingSessions.Value != c.blocking || row.DrainingSessions.Value != c.draining {
			t.Errorf("%s: blocking %v draining %v, want %d %d", c.name, row.BlockingSessions.Value, row.DrainingSessions.Value, c.blocking, c.draining)
		}
	}
}

func TestApplyNodeStateSaysWhatItCannotKnow(t *testing.T) {
	yes := true
	var row MachineFacts
	ApplyNodeState(&row, true, true, &yes, []proto.Session{working("a")}, nil, nil)
	if row.ControllerOutdated.Value != true || row.NodeOutdated.Value != true || row.WorkingAgents.Value != 1 {
		t.Fatalf("outdated row %+v", row)
	}
	row = MachineFacts{}
	ApplyNodeState(&row, true, true, nil, nil, errors.New("gone"), nil)
	if row.ControllerOutdated.Reason != "target_version_not_confirmed" || row.DrainingSessions.Reason != "sessions_unavailable" ||
		row.BlockingSessions.Reason != "sessions_unavailable" {
		t.Fatalf("unconfirmed row %+v", row)
	}
	row = MachineFacts{}
	ApplyNodeState(&row, false, true, &yes, []proto.Session{working("a")}, nil, nil)
	if row.ControllerOutdated.Reason != "connection_not_available" || row.DrainingSessions.Value != nil || row.BlockingSessions.Value != nil {
		t.Fatalf("unreachable row %+v", row)
	}
}
