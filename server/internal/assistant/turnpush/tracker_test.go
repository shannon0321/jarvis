package turnpush

import (
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// The manager's own cases, with its real readings of a child and of background work, are
// assistant/fleet_states_test.go TestTurnTracker; these hold the tracker to what it is told it reads.

func tracker(background bool) *Tracker {
	return New(Dependencies{
		Child:      func(s proto.Session) bool { return s.ParentSessionID != "" },
		Background: func(proto.Session) bool { return background },
	})
}

func TestAFinishedTurnLeftAlonePushesWithItsLength(t *testing.T) {
	t.Parallel()
	t0 := time.Date(2026, 11, 10, 9, 0, 0, 0, time.UTC)
	tr := tracker(false)
	tr.Working("m/s", t0)
	gen := tr.Ended("m/s", t0.Add(90*time.Second), false)
	if got := tr.StartOf("m/s"); !got.Equal(t0) {
		t.Fatalf("start %v", got)
	}
	v, took := tr.Settle("m/s", gen, proto.Session{Status: proto.StatusDone}, false, false, false, t0.Add(150*time.Second), time.Hour)
	if v != Push || took != 90*time.Second {
		t.Fatalf("%v %v", v, took)
	}
	if v, _ := tr.Settle("m/s", gen, proto.Session{Status: proto.StatusDone}, false, false, false, t0.Add(151*time.Second), time.Hour); v != Stale {
		t.Fatalf("settled twice: %v", v)
	}
}

func TestAChildsEndIsDroppedAndBackgroundWorkHolds(t *testing.T) {
	t.Parallel()
	t0 := time.Date(2026, 11, 10, 9, 0, 0, 0, time.UTC)
	child := tracker(false)
	child.Working("m/c", t0)
	gen := child.Ended("m/c", t0.Add(time.Minute), false)
	if v, _ := child.Settle("m/c", gen, proto.Session{Status: proto.StatusDone, ParentSessionID: "p"}, false, false, false, t0.Add(2*time.Minute), time.Hour); v != Drop {
		t.Fatalf("child: %v", v)
	}
	busy := tracker(true)
	busy.Working("m/b", t0)
	gen = busy.Ended("m/b", t0.Add(time.Minute), false)
	if v, _ := busy.Settle("m/b", gen, proto.Session{Status: proto.StatusDone}, false, false, false, t0.Add(2*time.Minute), time.Hour); v != Hold {
		t.Fatalf("background: %v", v)
	}
	if start, ok := busy.Drop("m/b", gen); !ok || !start.Equal(t0) {
		t.Fatalf("drop: %v %v", start, ok)
	}
}
