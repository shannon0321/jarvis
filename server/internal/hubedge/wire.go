// Package hubedge is the hub's edge: a thin process that holds the hub's
// listening sockets for as long as the service runs and relays every connection, byte for byte, to the hub process
// serving now (the active slot). A new hub binary is started next to the one serving, checks itself while the old one
// goes on, and only then do the two hand over: the edge holds new connections back for the second or two that takes
// (they wait, none is refused), the old one stops the way a planned stop does (hub_restarting, the machines and the
// event log handed over), the new one takes over, and the route moves to it. A new binary that cannot start never
// interrupts anything; one that fails while taking over is replaced by the binary that ran before.
//
// A new binary that would apply no migration to the database (its standby says Overlap) takes over without cutting the
// old one's requests short: the old one is drained instead of released. It gives up what only one hub may hold (the
// database writer, the machines, the manager, the WebSockets) the way a planned stop does and says drained; the new one
// is activated and serves every new connection, while the old one finishes the requests it already has, for up to
// DrainWait, and exits. A build that migrates the database, or one that cannot tell, keeps the strict order: the old
// one stops whole before the new one starts.
//
// The edge itself is never updated by the hub: it changes only when the service restarts (a deploy whose edge
// protocol is newer, a changed unit). Everything else — the hub's state, its database, its TLS certificate and pin —
// stays the slot's: the edge relays TCP and says whom (a PROXY protocol v2 header on every relayed connection).
package hubedge

import (
	"bufio"
	"encoding/json"
	"io"
	"sync"
	"time"
)

// Proto is the edge protocol this build speaks: what slots and `hub switch` say in hello / status. A slot speaks
// every protocol up to its own; an edge older than a binary's Proto is restarted by the deploy instead of switched.
// 2: drain and drained (a slot of protocol 1 is only ever released).
const Proto = 2

// DrainWait is how long a drained slot may go on finishing its requests once the next one serves: a policy budget
// (a long download, a streamed answer), not a measurement. The slot bounds its own HTTP drain by it; the edge kills it
// a little after.
const DrainWait = 120 * time.Second

// Message types between the edge and a slot (one JSON object per line, over two pipes the edge gives the slot), and
// between `personad hub switch` and the edge (over the control socket).
const (
	// slot -> edge
	MsgHello     = "hello"     // first thing: Proto, Version, Build, PID
	MsgStandby   = "standby"   // a standby slot checked itself (config, database) and waits for activate
	MsgReady     = "ready"     // listening on its sockets: the Manager can reconnect
	MsgAdmitted  = "admitted"  // this slot's Manager accepted a foreground RPC
	MsgFailed    = "failed"    // could not start (Reason); it exits
	MsgSwitch    = "switch"    // the active slot asks to be replaced by Binary (Kind update or rollback)
	MsgConfirmed = "confirmed" // the update this slot is the result of is confirmed (selfupdate.go confirm)
	MsgDrained   = "drained"   // a draining slot gave up what only one hub may hold: the next one may activate

	// edge -> slot
	MsgActivate     = "activate"      // a standby slot starts serving (its database migrations, the machines…)
	MsgRelease      = "release"       // stop now, the way a planned stop does; the process exits
	MsgDrain        = "drain"         // stop taking work and hand over, say drained, finish the requests in flight, exit
	MsgSwitchFailed = "switch_failed" // the binary asked for did not come up (Reason): this slot stays active

	// hub switch <-> edge
	MsgStatus   = "status"   // request; the reply carries Proto, Version, Build, Binary, PID, Slot
	MsgProgress = "progress" // a switch's phase (Phase), while it runs
	MsgDone     = "done"     // a switch's end: OK, or Reason
)

// Kinds of switch.
const (
	KindUpdate   = "update"   // the hub's self-update: confirmed by the new slot, else rolled back (Expect is its build)
	KindRollback = "rollback" // back to the binary that ran before (the files are already restored)
	KindDeploy   = "deploy"   // a binary put in place by hand or by deploy.sh (hub switch)
)

// Msg is every message; T says which, the rest is what that one carries.
type Msg struct {
	T       string `json:"t"`
	Proto   int    `json:"proto,omitempty"`
	Version string `json:"version,omitempty"`
	Build   int64  `json:"build,omitempty"`
	PID     int    `json:"pid,omitempty"`
	Slot    string `json:"slot,omitempty"`
	Binary  string `json:"binary,omitempty"`
	Prev    string `json:"prev,omitempty"` // the binary to go back to when Binary fails while taking over
	Kind    string `json:"kind,omitempty"`
	Expect  int64  `json:"expect,omitempty"` // the build Binary must say it is (0: any)
	Phase   string `json:"phase,omitempty"`
	Edge    string `json:"edge,omitempty"` // status: the edge's own version (Version and Build are the serving slot's)
	OK      bool   `json:"ok,omitempty"`
	Reason  string `json:"reason,omitempty"`
	// Overlap: standby, this slot would apply no migration to the database the serving slot uses, so the serving one
	// may be drained rather than released; done, the switch drained it.
	Overlap bool `json:"overlap,omitempty"`
	// A source switch checks the serving generation inside the edge queue.
	SourceFrom    string `json:"source_from,omitempty"`
	Child         bool   `json:"child,omitempty"`
	SourceBarrier bool   `json:"source_barrier,omitempty"`
	Admission     bool   `json:"admission,omitempty"`     // ready: a Manager receipt follows
	ManagerSince  int64  `json:"manager_since,omitempty"` // admitted: bus connection epoch
}

// lineWriter writes messages whole, one per line, from any goroutine.
type lineWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (l *lineWriter) send(m Msg) error {
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	_, err = l.w.Write(append(b, '\n'))
	return err
}

// readMsgs sends each line r carries to out until r ends, then closes out. A line that is not a message is skipped.
func readMsgs(r io.Reader, out chan<- Msg) {
	defer close(out)
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 4096), 1<<20)
	for sc.Scan() {
		var m Msg
		if json.Unmarshal(sc.Bytes(), &m) == nil && m.T != "" {
			out <- m
		}
	}
}
