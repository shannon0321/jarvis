package releaseplan

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// fakeFleet is a hub with the machines it is given; after the given number of looks, the hub's own machine's
// controller is current (its host's own work ending).
type fakeFleet struct {
	mu       sync.Mutex
	nodes    map[string]*Node
	order    []string
	after    int
	looks    int
	reported []string
}

func (f *fakeFleet) fleet() Fleet {
	return Fleet{
		Machines: func() []Node {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.looks++
			if f.after >= 0 && f.looks > f.after {
				f.nodes["hub-mac"].Machine.NodeMismatch = false
			}
			var out []Node
			for _, id := range f.order {
				out = append(out, *f.nodes[id])
			}
			return out
		},
		Logf: func(format string, args ...any) {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.reported = append(f.reported, fmt.Sprintf(format, args...))
		},
		Within: 5 * time.Second, Every: time.Millisecond,
	}
}

func newFake() *fakeFleet {
	f := &fakeFleet{nodes: map[string]*Node{}, after: 2}
	add := func(id, kind string, online, mismatch bool, sessions ...proto.Session) {
		f.order = append(f.order, id)
		f.nodes[id] = &Node{Machine: proto.Machine{ID: id, Name: id, Kind: kind, Online: online, NodeVersion: "v1", NodeMismatch: mismatch},
			Sessions: sessions}
	}
	add("hub-mac", "local", true, true, proto.Session{SessionID: "a", State: proto.StateWorking, RunnerStale: true})
	add("linux-box", "ssh", true, false)
	add("asleep", "link", false, true)
	return f
}

// The report waits for every reachable controller to be current, then says each machine in a line.
func TestSettleReports(t *testing.T) {
	f := newFake()
	machines := Settle(context.Background(), f.fleet())
	if f.looks < 3 {
		t.Fatalf("the report looked %d times: it did not wait for the hub machine's controller", f.looks)
	}
	want := []string{
		"hub-mac: controller current / 1 draining session",
		"linux-box: controller current / 0 draining sessions",
		"asleep: not reachable",
	}
	if got := Lines(machines); !slices.Equal(got, want) {
		t.Fatalf("report %q, want %q", got, want)
	}
	if !slices.Equal(f.reported, []string{"release: " + want[0], "release: " + want[1], "release: " + want[2]}) {
		t.Fatalf("logged %q", f.reported)
	}
}

// A controller that stays outdated (its turn has not come, or its host still runs work of its own) is reported so once
// the wait is over.
func TestSettleReportsAnOutdatedControllerAfterItsWait(t *testing.T) {
	f := newFake()
	f.after = -1
	fleet := f.fleet()
	fleet.Within = 20 * time.Millisecond
	start := time.Now()
	machines := Settle(context.Background(), fleet)
	if time.Since(start) < fleet.Within {
		t.Fatal("the report did not wait for the outdated controller")
	}
	if got := machines[0].String(); got != "controller outdated / 1 draining session" {
		t.Fatalf("hub-mac: %q", got)
	}
}

// The counts are the manager's (fleettext ApplyNodeState): blocking only under an outdated controller, draining for an
// old runner's work; work outside both, finished work and deleted sessions count for neither.
func TestClassifyCountsAsTheManagerDoes(t *testing.T) {
	working := func(s proto.Session) proto.Session { s.State = proto.StateWorking; return s }
	deleted := working(proto.Session{ControllerDriven: true, Hierarchy: &proto.SessionHierarchy{Deleted: true}})
	sessions := []proto.Session{
		working(proto.Session{ControllerDriven: true}),
		working(proto.Session{ControllerDriven: true}),
		working(proto.Session{RunnerDriven: true}),
		working(proto.Session{RunnerStale: true}),
		working(proto.Session{}),                    // the agent's own process
		{RunnerStale: true, State: proto.StateIdle}, // done
		deleted,
	}
	outdated := Classify(Node{Machine: proto.Machine{ID: "m", Online: true, NodeVersion: "v1", NodeMismatch: true}, Sessions: sessions})[0]
	if outdated.Blocking != 2 || outdated.Draining != 2 {
		t.Fatalf("outdated controller: %+v; want 2 blocking, 2 draining", outdated)
	}
	if got := outdated.String(); got != "controller outdated, 2 sessions hold its activation / 2 draining sessions" {
		t.Fatalf("outdated: %q", got)
	}
	current := Classify(Node{Machine: proto.Machine{ID: "m", Online: true, NodeVersion: "v2"}, Sessions: sessions})[0]
	if current.Blocking != 0 || current.Draining != 1 || current.String() != "controller current / 1 draining session" {
		t.Fatalf("current controller: %+v %q", current, current.String())
	}
	unknown := Classify(Node{Machine: proto.Machine{ID: "m", Name: "Mac", Online: true}})[0]
	if got := strings.Join(Lines([]Machine{unknown}), ""); got != "Mac: controller unknown / 0 draining sessions" {
		t.Fatalf("no build reported: %q", got)
	}
	one := Machine{Name: "x", Reachable: true, Current: new(bool), Blocking: 1}
	if got := one.String(); got != "controller outdated, 1 session holds its activation / 0 draining sessions" {
		t.Fatalf("one blocking: %q", got)
	}
}
