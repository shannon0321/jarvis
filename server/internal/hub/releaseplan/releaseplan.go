// Package releaseplan is the one order a release runs in, whoever runs it (the hub updating itself, deploy.sh):
//
//  1. Stage: every artifact is in place and checked before anything serving changes: the hub's binary and the programs
//     beside it, the web client, and the node package of every platform the machines run.
//  2. SwitchHub: the hub's edge moves to the new build (overlapped when it changes no schema, internal/hubedge).
//  3. SwapControllers: the node packages go where Redeploy takes them, the manager redeploys each connected machine
//     whose node is not this build through its resident updater (devices.update_nodes), and the hub's own machine's
//     resident activates the build already installed there (its Redeploy). Each controller activates as soon as the
//     work its host runs itself ends; the node service starts the new runner generation by itself, and sessions in
//     runners of the old one finish there.
//  4. Report: per machine, whether its controller is current, and how many sessions still drain in old runners.
//
// The hub's update runs 1 and 2 in the process the switch replaces (selfupdate_install.go) and 3 and 4 in the new one
// once it confirmed the update (selfupdate.go confirm): the switch is where one process hands the release on. A
// failing step ends the plan; what comes after it does not run.
package releaseplan

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// Node is one machine as the hub knows it: the manager's last snapshot of it and its last session list.
type Node struct {
	Machine  proto.Machine
	Sessions []proto.Session
}

// Fleet is what steps 3 and 4 need of the hub.
type Fleet struct {
	// SwapPackages puts the release's node packages where Redeploy takes them and has the managers redeploy the
	// machines whose node is not this build (they skip the hub's own machine).
	SwapPackages func(context.Context) error
	// Redeploy is one machine's Redeploy: for the hub's own machine its resident activates the installed build.
	Redeploy func(ctx context.Context, machine string) error
	// Machines is every machine now.
	Machines func() []Node
	// Off: node updates are off (hub.json auto_update_nodes, the update settings): the packages go in place and no
	// controller is swapped.
	Off  bool
	Logf func(format string, args ...any)
	// Within is how long the report waits for the controllers (zero: SettleWithin), Every how often it looks (zero:
	// two seconds).
	Within, Every time.Duration
}

// SettleWithin is how long a release's report waits for every reachable controller to be current: a policy budget, not
// a measurement. A controller whose host still runs work of its own activates later; the report says so.
const SettleWithin = 2 * time.Minute

// Swap is step 3. The packages come first, so that the hub's own machine and every Redeploy after it take this
// release's build; then the hub's machine, which the managers' update skips, is redeployed when its controller is
// not current. A packages error ends the step before any controller is asked; the hub machine's error is logged (the
// report shows its controller as it is).
func Swap(ctx context.Context, f Fleet) error {
	if err := f.SwapPackages(ctx); err != nil {
		return err
	}
	if f.Off {
		return nil
	}
	for _, n := range f.Machines() {
		m := Classify(n)[0]
		if n.Machine.Kind != "local" || !m.Reachable || m.Current == nil || *m.Current {
			continue
		}
		if c := n.Machine.CanDeploy; c != nil && !*c {
			f.logf("release: %s: its controller cannot be swapped from here: %s", m.Name, n.Machine.DeployReason)
			continue
		}
		if err := f.Redeploy(ctx, n.Machine.ID); err != nil {
			f.logf("release: %s: swap its controller: %v", m.Name, err)
		}
	}
	return nil
}

// Settle is step 4: it waits, up to f.Within, for every reachable machine's controller to be current, then reports
// each machine as it is, a line each in f's log ("release: <name>: controller current / 0 draining sessions"), and
// returns them. It ends early with ctx, reporting what it has.
func Settle(ctx context.Context, f Fleet) []Machine {
	within, every := f.Within, f.Every
	if within <= 0 {
		within = SettleWithin
	}
	if every <= 0 {
		every = 2 * time.Second
	}
	deadline := time.Now().Add(within)
	for {
		machines := Classify(f.Machines()...)
		done := settled(machines) || !time.Now().Before(deadline)
		if !done {
			select {
			case <-ctx.Done():
				done = true
			case <-time.After(every):
			}
		}
		if done {
			for _, line := range Lines(machines) {
				f.logf("release: %s", line)
			}
			return machines
		}
	}
}

func settled(machines []Machine) bool {
	for _, m := range machines {
		if m.Reachable && (m.Current == nil || !*m.Current) {
			return false
		}
	}
	return true
}

func (f Fleet) logf(format string, args ...any) {
	if f.Logf != nil {
		f.Logf(format, args...)
	}
}

// Machine is one machine's line of the report. Current and the session counts are what the manager reports as
// controller_outdated, blocking_sessions and draining_sessions (internal/assistant/fleettext ApplyNodeState, which the
// hub does not import: it reads the same facts from its own copy of the manager's state).
type Machine struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Reachable bool   `json:"reachable"`
	// Current: its serving controller is the hub's build; nil when that cannot be told (not reachable, no build
	// reported).
	Current *bool `json:"controller_current,omitempty"`
	// Blocking: sessions at work that an outdated controller drives itself (a headless conversation, a companion in
	// it, a start): its activation waits for them. Draining: sessions at work in runners of an older build, which
	// finish there while the activation goes on.
	Blocking int `json:"blocking_sessions"`
	Draining int `json:"draining_sessions"`
	// Summary is String, for a reader that only prints it (scripts/deploy/release_report.py).
	Summary string `json:"summary"`
}

// Classify reads each node's report line.
func Classify(nodes ...Node) []Machine {
	out := make([]Machine, 0, len(nodes))
	for _, n := range nodes {
		m := Machine{ID: n.Machine.ID, Name: n.Machine.Name, Reachable: n.Machine.Online}
		if m.Name == "" {
			m.Name = m.ID
		}
		if m.Reachable && (n.Machine.NodeVersion != "" || n.Machine.NodeIncompatible != "") {
			current := !n.Machine.NodeMismatch && n.Machine.NodeIncompatible == ""
			m.Current = &current
		}
		old := m.Current != nil && !*m.Current
		for i := range n.Sessions { // by index: a session is large
			s := &n.Sessions[i]
			switch {
			case !m.Reachable || s.IsDeleted() || !s.AtWork():
			case s.ControllerDriven:
				if old { // a current controller has no activation to hold
					m.Blocking++
				}
			case s.RunnerStale || s.RunnerDriven && old:
				m.Draining++
			}
		}
		m.Summary = m.String()
		out = append(out, m)
	}
	return out
}

// String is the machine's report: "controller current / 2 draining sessions", "controller outdated, 1 session
// holds its activation / 0 draining sessions", "not reachable".
func (m Machine) String() string {
	if !m.Reachable {
		return "not reachable"
	}
	var b strings.Builder
	switch {
	case m.Current == nil:
		b.WriteString("controller unknown")
	case *m.Current:
		b.WriteString("controller current")
	default:
		b.WriteString("controller outdated")
		if m.Blocking > 0 {
			fmt.Fprintf(&b, ", %s %s its activation", count(m.Blocking, "session"), plural(m.Blocking, "holds", "hold"))
		}
	}
	fmt.Fprintf(&b, " / %s", count(m.Draining, "draining session"))
	return b.String()
}

// Lines is the report: one line per machine, "<name>: <its report>".
func Lines(machines []Machine) []string {
	out := make([]string, 0, len(machines))
	for _, m := range machines {
		out = append(out, m.Name+": "+m.String())
	}
	return out
}

func count(n int, noun string) string { return fmt.Sprintf("%d %s", n, plural(n, noun, noun+"s")) }

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}
