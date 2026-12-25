package releaseplan

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// fakeFleet is a hub with the machines it is given; a Redeploy makes that machine's controller current after the
// given number of looks (its host's own work ending).
type fakeFleet struct {
	mu       sync.Mutex
	calls    []string
	nodes    map[string]*Node
	order    []string
	after    int
	pending  map[string]int
	pkgErr   error
	looks    int
	reported []string
}

func (f *fakeFleet) call(s string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, s)
}

func (f *fakeFleet) fleet(off bool) Fleet {
	return Fleet{
		Off: off,
		SwapPackages: func(context.Context) error {
			f.call("packages")
			return f.pkgErr
		},
		Redeploy: func(_ context.Context, id string) error {
			f.call("redeploy " + id)
			f.mu.Lock()
			f.pending[id] = f.after
			f.mu.Unlock()
			return nil
		},
		Machines: func() []Node {
			f.call("machines")
			f.mu.Lock()
			defer f.mu.Unlock()
			f.looks++
			var out []Node
			for _, id := range f.order {
				n := f.nodes[id]
				if left, ok := f.pending[id]; ok {
					if left <= 0 {
						n.Machine.NodeMismatch = false
						delete(f.pending, id)
					} else {
						f.pending[id] = left - 1
					}
				}
				out = append(out, *n)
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
	f := &fakeFleet{nodes: map[string]*Node{}, pending: map[string]int{}, after: 2}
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

// Past the switch a release swaps the packages first (every Redeploy after takes this build), then the hub's own
// machine's controller (the managers' update skips it; the other machines are theirs), and reports once the
// controllers are current.
func TestSwapThenReport(t *testing.T) {
	f := newFake()
	fleet := f.fleet(false)
	if err := Swap(context.Background(), fleet); err != nil {
		t.Fatal(err)
	}
	machines := Settle(context.Background(), fleet)
	if got := f.calls[:3]; !slices.Equal(got, []string{"packages", "machines", "redeploy hub-mac"}) {
		t.Fatalf("calls %v: want the packages, then the hub's machine redeployed", f.calls)
	}
	if slices.Contains(f.calls, "redeploy linux-box") || slices.Contains(f.calls, "redeploy asleep") {
		t.Fatalf("calls %v: only the hub's own machine is redeployed here", f.calls)
	}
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

// Packages that do not go in place end the step before any controller is asked; with node updates off, the packages go
// in place and no controller is swapped.
func TestSwapStopsAndHolds(t *testing.T) {
	f := newFake()
	f.pkgErr = errors.New("disk full")
	if err := Swap(context.Background(), f.fleet(false)); err == nil || !slices.Equal(f.calls, []string{"packages"}) {
		t.Fatalf("Swap = %v after %v; want the packages' error and nothing after", err, f.calls)
	}
	f = newFake()
	if err := Swap(context.Background(), f.fleet(true)); err != nil || !slices.Equal(f.calls, []string{"packages"}) {
		t.Fatalf("Swap with node updates off = %v after %v; want the packages only", err, f.calls)
	}
}

// A controller that stays outdated (its host still runs work of its own) is reported so once the wait is over.
func TestSettleReportsAnOutdatedControllerAfterItsWait(t *testing.T) {
	f := newFake()
	fleet := f.fleet(true)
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
