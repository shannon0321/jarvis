package hub

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/shannon0321/jarvis/server/internal/devicewire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// restartHub is a hub whose two managers carry a computer each, with an open page: what a release does to that page.
type restartHub struct {
	*Hub
	page *client
}

func newRestartHub(t *testing.T) *restartHub {
	t.Helper()
	x := &restartHub{Hub: newPerManagerHub(t, false), page: &client{out: make(chan []byte, 256), subs: map[[2]string]bool{}, role: roleFull}}
	x.clients[x.page] = struct{}{}
	x.back(devicesOwner, "ma", connected)
	x.back(perManagerOther, "mb", connected)
	for _, id := range []string{"ma", "mb"} {
		m := x.machineByID(id)
		m.mu.Lock()
		m.sessions = []proto.Session{{MachineID: id, SessionID: "s-" + id, Status: proto.StatusWorking, State: proto.StateWorking}}
		m.mu.Unlock()
	}
	x.told(t)
	return x
}

func connected(s *devicewire.State) { s.Connected, s.ConnectedAt = true, time.Now() }

// handedOver: the manager before this one left it what the computer was like, and its node is still on its way
// (internal/devices warm.go).
func handedOver(s *devicewire.State) { s.WarmUntil = time.Now().Add(30 * time.Second) }

// back: a manager connected and reports its computer.
func (x *restartHub) back(owner, computer string, as func(*devicewire.State)) {
	x.devicesConnected(owner)
	s := devicewire.State{Machine: proto.Machine{ID: computer, Kind: "ssh", Online: true}, Info: proto.NodeInfo{Hostname: computer}}
	as(&s)
	x.applyDeviceStatesFrom(owner, devicewire.States{Machines: []devicewire.State{s}})
}

// gone: the connection of the manager that carries ma ended.
func (x *restartHub) gone() { x.nodeWorkers.Go(func() { x.devicesGone(devicesOwner) }) }

// told is what the page was told of the computers and their sessions since it was last asked.
func (x *restartHub) told(t *testing.T) []string {
	t.Helper()
	synctest.Wait()
	var out []string
	for {
		var f struct {
			Type      string          `json:"type"`
			Machines  []proto.Machine `json:"machines"`
			MachineID string          `json:"machine_id"`
			Sessions  []proto.Session `json:"sessions"`
		}
		select {
		case b := <-x.page.out:
			if err := json.Unmarshal(b, &f); err != nil {
				t.Fatal(err)
			}
		default:
			return out
		}
		switch f.Type {
		case "machines":
			var list []string
			for _, m := range f.Machines {
				list = append(list, m.ID+map[bool]string{true: " online", false: " offline"}[m.Online])
			}
			out = append(out, strings.Join(list, ", "))
		case "sessions":
			for _, s := range f.Sessions {
				out = append(out, s.SessionID+" "+string(s.State))
			}
		}
	}
}

// A release restarts the manager within seconds: an open page hears of no computer going offline, nor of a session
// whose state is not known, however often that happens.
func TestAManagersRestartShowsNoComputerOffline(t *testing.T) {
	for _, c := range []struct {
		name string
		run  func(*restartHub)
	}{
		{"back at once", func(x *restartHub) {
			x.gone()
			synctest.Sleep(200 * time.Millisecond)
			x.back(devicesOwner, "ma", handedOver)
		}},
		{"back after nine seconds", func(x *restartHub) {
			x.gone()
			synctest.Sleep(9900 * time.Millisecond)
			x.back(devicesOwner, "ma", handedOver)
		}},
		{"gone again as the first wait ends", func(x *restartHub) {
			x.gone()
			synctest.Sleep(2 * time.Second)
			x.back(devicesOwner, "ma", connected)
			synctest.Sleep(7 * time.Second)
			x.gone()
			synctest.Sleep(5 * time.Second)
			x.back(devicesOwner, "ma", handedOver)
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				x := newRestartHub(t)
				c.run(x)
				synctest.Sleep(2 * time.Second)
				x.back(devicesOwner, "ma", connected)
				synctest.Sleep(time.Minute)
				told := x.told(t)
				if len(told) == 0 || slices.ContainsFunc(told, func(s string) bool { return s != "ma online, mb online" }) {
					t.Fatalf("the page was told %q", told)
				}
				if s := x.machineByID("ma").snapshot(); !s.Online || s.Error != "" {
					t.Fatalf("ma afterwards: %+v", s)
				}
			})
		})
	}
}

// A manager that stays away, or comes back without a word of its computers: they show offline once the time a restart
// takes is over, with why, and the other manager's stay as they are.
func TestAComputerWhoseManagerStaysAwayShowsOfflineSoon(t *testing.T) {
	for _, c := range []struct {
		name string
		then func(*restartHub)
	}{
		{"it never comes back", func(*restartHub) {}},
		{"it connects and reports nothing", func(x *restartHub) { x.devicesConnected(devicesOwner) }},
	} {
		t.Run(c.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				x := newRestartHub(t)
				x.gone()
				synctest.Sleep(3 * time.Second)
				c.then(x)
				synctest.Sleep(6900 * time.Millisecond)
				if told := x.told(t); len(told) != 0 {
					t.Fatalf("after 9.9 s the page was told %q", told)
				}
				synctest.Sleep(200 * time.Millisecond)
				if told, want := x.told(t), []string{"ma offline, mb online", "s-ma " + string(proto.StateUnknown)}; !slices.Equal(told, want) {
					t.Fatalf("after 10.1 s the page was told %q, want %q", told, want)
				}
				if s := x.machineByID("ma").snapshot(); s.Error != i18n.Localize(errAssistantOffline, x.userLang()) {
					t.Fatalf("ma says %q", s.Error)
				}
				synctest.Sleep(time.Minute)
				if told := x.told(t); len(told) != 0 {
					t.Fatalf("later the page was told %q", told)
				}
			})
		})
	}
}

// A computer given to another manager while its own is away is that one's to speak for: what it says of it stands.
func TestAComputerThatMovedMeanwhileSaysWhatItsNewManagerSays(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		x := newRestartHub(t)
		x.gone()
		synctest.Sleep(2 * time.Second)
		if _, err := x.moveMachine(context.Background(), "ma", perManagerOther); err != nil {
			t.Fatal(err)
		}
		x.applyDeviceStatesFrom(perManagerOther, devicewire.States{Machines: []devicewire.State{
			{Machine: proto.Machine{ID: "ma", Kind: "ssh", Error: "no route to host"}},
			{Machine: proto.Machine{ID: "mb", Kind: "ssh", Online: true}, Connected: true, ConnectedAt: time.Now()},
		}})
		synctest.Sleep(time.Minute)
		if s := x.machineByID("ma").snapshot(); s.Online || s.Error != "no route to host" {
			t.Fatalf("ma says online %v, %q", s.Online, s.Error)
		}
	})
}

// Showing the computers as they were does not pretend they can be reached: a call fails at once, and what ran on the
// connection has ended.
func TestAComputerShownAsItWasTakesNoCall(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		x := newRestartHub(t)
		m := x.machineByID("ma")
		if m.portStreams() == nil {
			t.Fatal("ma has no connection to forward a port on")
		}
		x.gone()
		synctest.Sleep(time.Second)
		if s := m.snapshot(); !s.Online || s.LastSeen.IsZero() {
			t.Fatalf("ma a second later: %+v", s)
		}
		began := time.Now()
		if err := m.call(context.Background(), "test.ping", map[string]any{}, nil); !errors.Is(err, errManagerOffline) || time.Since(began) != 0 || m.reachable() {
			t.Fatalf("a call answered %v after %v, reachable %v", err, time.Since(began), m.reachable())
		}
		if m.portStreams() != nil {
			t.Fatal("a port is still forwarded on the connection that ended")
		}
		synctest.Sleep(time.Minute)
	})
}

// A superseded disconnect wait cannot wipe mesh records or clobber an already-offline machine during a newer restart,
// and a second disconnect without a report in between broadcasts offline only once.
func TestSupersededOrDuplicateDisconnectLeavesNewerRestartAlone(t *testing.T) {
	t.Run("back-to-back restart keeps already-offline machine and mesh entries intact", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			x := newRestartHub(t)
			reportBoth := func() {
				x.devicesConnected(devicesOwner)
				x.applyDeviceStatesFrom(devicesOwner, devicewire.States{
					Machines: []devicewire.State{
						{Machine: proto.Machine{ID: "ma", Kind: "ssh", Online: true}, Info: proto.NodeInfo{Hostname: "ma"}, Connected: true, ConnectedAt: time.Now()},
						{Machine: proto.Machine{ID: "mc", Kind: "ssh", Online: false, Error: "connection refused"}, Info: proto.NodeInfo{Hostname: "mc"}},
					},
					Entries: []devicewire.RecMachine{{ID: "ma"}, {ID: "mc"}},
				})
			}
			reportBoth()
			x.told(t)

			x.gone() // G1: deadline t+10s
			synctest.Sleep(2 * time.Second)
			reportBoth() // manager back and reports at t=2s
			x.told(t)
			synctest.Sleep(7 * time.Second)
			x.gone()                        // G2: deadline t+19s
			synctest.Sleep(2 * time.Second) // t=11s: G1's 10s timer has expired; G2 still has 8s left

			if told := x.told(t); len(told) != 0 {
				t.Fatalf("at t=11s (2s into second restart), page was told %q", told)
			}
			if s := x.machineByID("mc").snapshot(); s.Error != "connection refused" {
				t.Fatalf("mc error was clobbered to %q", s.Error)
			}
			x.devices.mu.Lock()
			recCount := len(x.devices.recEntries[devicesOwner])
			x.devices.mu.Unlock()
			if recCount != 2 {
				t.Fatalf("recEntries[%s] wiped early: got %d, want 2", devicesOwner, recCount)
			}

			// At t=19.1s, G2's deadline expires cleanly once.
			synctest.Sleep(8100 * time.Millisecond)
			if told := x.told(t); !slices.Contains(told, "ma offline, mc offline, mb online") {
				t.Fatalf("at t=19.1s page was told %q", told)
			}
			if s := x.machineByID("mc").snapshot(); s.Error != i18n.Localize(errAssistantOffline, x.userLang()) {
				t.Fatalf("mc error after G2 = %q", s.Error)
			}
			synctest.Sleep(time.Minute)
		})
	})

	t.Run("disconnect reconnect without report then disconnect broadcasts offline once", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			x := newRestartHub(t)
			x.gone()
			synctest.Sleep(2 * time.Second)
			x.devicesConnected(devicesOwner)
			synctest.Sleep(2 * time.Second)
			x.gone()
			synctest.Sleep(6100 * time.Millisecond) // t=10.1s
			if told, want := x.told(t), []string{"ma offline, mb online", "s-ma " + string(proto.StateUnknown)}; !slices.Equal(told, want) {
				t.Fatalf("after 10.1 s page was told %q, want %q", told, want)
			}
			synctest.Sleep(10 * time.Second) // past second disconnect's 10s deadline (t=14s)
			if told := x.told(t); len(told) != 0 {
				t.Fatalf("duplicate offline broadcast after second disconnect: %q", told)
			}
		})
	})
}
