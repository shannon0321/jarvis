package mcpledger

import (
	"errors"
	"slices"
	"sync"

	"github.com/shannon0321/jarvis/server/internal/identity"
	"github.com/shannon0321/jarvis/server/internal/update"
)

// Host identifies the resident and its current Manager connection. A transport
// resume preserves both. A new Manager connection changes only Connection.
type Host struct {
	Root, UID, Machine, Version, Connection string
}

type Proof struct {
	Settled  bool      `json:"-"`
	Epoch    uint64    `json:"epoch"`
	Phase    string    `json:"phase"`
	Released bool      `json:"released"`
	Complete bool      `json:"inventory_complete"`
	Receipts []Receipt `json:"receipts"`
}

type receiptStore interface {
	Record(Intent, string) (string, error)
	Receipts() []Receipt
	SettleAbandoned() error
}

type enrollment struct {
	remote, settled bool
	recording       map[string]chan struct{}
	epoch           uint64
	pin             update.ManagerBinding
	phase           string
	sealed          bool
	released        bool
	cut             uint64
	pending         int
	invalid         bool
	journal         receiptStore
}

// Drain belongs to the resident, across Manager connections. The publisher
// owns the enrollment. This Node can attest only to its own tool inventory.
type Drain struct {
	Generation string
	observe    sync.Mutex
	mu         sync.Mutex
	current    *enrollment
	connection string
	active     int
	revision   uint64
}

func NewDrain() Drain { return Drain{Generation: identity.NewUUID()} }

func (d *Drain) Attach() string {
	id := identity.NewUUID()
	d.mu.Lock()
	defer d.mu.Unlock()
	d.connection = id
	if d.current != nil && !d.current.settled {
		d.current.released = false
	}
	return id
}

// Observe consumes only the publisher's atomic local receipt. A remote
// enrollment is advanced by the authenticated relay, never by a local file.
func (d *Drain) Observe(h Host) *Proof {
	d.observe.Lock()
	defer d.observe.Unlock()
	d.mu.Lock()
	c := d.current
	if d.connection != h.Connection || c != nil && c.remote {
		d.mu.Unlock()
		return nil
	}
	d.mu.Unlock()
	state, err := update.ReadSourceState(h.Root)
	if err != nil || state == nil {
		d.revoke()
		return nil
	}
	p := state.Pending
	if p == nil {
		if state.Active.Roles["manager"].Version != "" {
			d.retire(state.Epoch)
		}
		return nil
	}
	if c != nil && p.Epoch > c.epoch {
		d.retire(p.Epoch)
	}
	if p.ManagerDrain == nil || p.Child || !slices.Contains(p.Changed, "manager") ||
		(h.Version != p.Resident.Version && h.Version != p.Candidate.Roles["node"].Version) {
		d.revoke()
		return nil
	}
	return d.apply(h, update.ManagerWindow{Epoch: p.Epoch, Phase: p.Phase, Machine: p.LocalNode,
		ManagerPeer: update.ManagerPeer{UID: p.Resident.UID, Pin: p.ManagerDrain, Release: p.ManagerRelease, Settled: p.ResidentSettled}}, false)
}

// Relay is called from devices.connected on a full join and from the
// publisher's identity-checked devices.call. Only a pinned participant has
// a publisher that can reconcile its originals.
func (d *Drain) Relay(h Host, w update.ManagerWindow) *Proof {
	d.observe.Lock()
	defer d.observe.Unlock()
	if w.Epoch == 0 || w.Pin == nil {
		return nil
	}
	return d.apply(h, w, true)
}

func terminal(rows []Receipt) bool {
	return !slices.ContainsFunc(rows, func(r Receipt) bool { return r.State != Completed && r.State != Failed })
}

func settled(phase string, rows []Receipt) bool {
	if phase == "reverting" {
		return !slices.ContainsFunc(rows, func(r Receipt) bool {
			return r.State != Completed && r.State != Failed && r.State != Held
		})
	}
	return terminal(rows)
}

// retire also covers missing the final grant observation. The next source
// epoch is insufficient by itself. Every prior original must be terminal, or
// explicitly settled during withdrawal with zero uncertain dispatches.
func (d *Drain) retire(epoch uint64) {
	d.mu.Lock()
	c, revision := d.current, d.revision
	if c == nil || epoch < c.epoch || c.invalid || c.pending != 0 {
		d.mu.Unlock()
		return
	}
	alreadySettled, phase := c.settled, c.phase
	d.mu.Unlock()
	receipts := c.journal.Receipts()
	if alreadySettled {
		if !settled(phase, receipts) {
			return
		}
	} else if !terminal(receipts) {
		return
	}
	d.mu.Lock()
	if d.current == c && !c.invalid && (c.released || d.active == 0 && d.revision == revision) {
		d.current = nil
	}
	d.mu.Unlock()
}

func (d *Drain) apply(h Host, w update.ManagerWindow, remote bool) *Proof {
	pin := *w.Pin
	if w.Epoch == 0 || w.UID == "" || w.UID != h.UID || w.Machine == "" || w.Machine != h.Machine ||
		pin.Resident != d.Generation || pin.Version != h.Version || h.Connection == "" || pin.Connection == "" {
		return nil
	}
	d.mu.Lock()
	c := d.current
	if h.Connection != d.connection || c != nil && (c.remote != remote || w.Epoch < c.epoch) {
		d.mu.Unlock()
		return nil
	}
	if c == nil || w.Epoch > c.epoch {
		if pin.Connection != h.Connection || c != nil && !c.settled {
			d.mu.Unlock()
			return nil
		}
		d.mu.Unlock()
		book, err := OpenHandover(h.Root, w.Epoch, d.Generation)
		if err != nil {
			return nil
		}
		d.mu.Lock()
		if h.Connection != d.connection {
			d.mu.Unlock()
			return nil
		}
		c = &enrollment{epoch: w.Epoch, pin: pin, journal: book, remote: remote, recording: make(map[string]chan struct{})}
		d.current = c
	}
	if c.pin != pin {
		d.mu.Unlock()
		return nil
	}
	c.phase = w.Phase
	if d.active == 0 {
		c.sealed = true
	}
	grant := w.Release
	released := c.settled || c.sealed && grant != nil && grant.Resident == d.Generation && grant.Connection == h.Connection &&
		(w.Phase == "reverting" || w.Phase == "verifying" && h.Connection != pin.Connection)
	if released && !c.released {
		c.cut, c.pending = d.revision, d.active
	}
	c.released = released
	snapshot := Proof{Epoch: c.epoch, Phase: c.phase, Released: released}
	if released && c.pending != 0 {
		d.mu.Unlock()
		return &snapshot
	}
	revision := d.revision
	d.mu.Unlock()
	snapshot.Receipts = c.journal.Receipts()
	d.mu.Lock()
	snapshot.Complete = c.sealed && !c.invalid && (released || d.active == 0 && revision == d.revision) && d.connection == h.Connection
	if w.Settled && released && snapshot.Complete {
		if terminal(snapshot.Receipts) {
			c.settled = true
		} else if w.Phase == "reverting" && settled("reverting", snapshot.Receipts) && d.active == 0 && revision == d.revision {
			d.mu.Unlock()
			err := c.journal.SettleAbandoned()
			d.mu.Lock()
			if err == nil && d.current == c && !c.invalid && d.active == 0 && revision == d.revision && d.connection == h.Connection {
				c.settled = true
			}
		}
	}
	snapshot.Settled = c.settled
	d.mu.Unlock()
	return &snapshot
}

func (d *Drain) revoke() {
	d.mu.Lock()
	defer d.mu.Unlock()
	if c := d.current; c != nil && !c.settled {
		c.released = false
	}
}

// Call holds admission until the caller's final reply is written. The result
// of an uncertain prior dispatch may be queried, never reissued as fresh.
type Call struct {
	drain  *Drain
	cohort *enrollment
	intent Intent
	serial uint64
	Prior  bool
	State  string
}

var ErrHeld = errors.New("tool retained during Manager handover")

func (d *Drain) Enter(conn string, in Intent, completion bool) (*Call, error) {
	d.mu.Lock()
	// Wait for this original's reservation before deciding whether this is
	// a resume or unrelated new work. Never wait under the admission lock.
	for d.current != nil && d.current.recording[in.Attempt] != nil {
		done := d.current.recording[in.Attempt]
		d.mu.Unlock()
		<-done
		d.mu.Lock()
	}
	if d.connection != conn {
		d.mu.Unlock()
		return nil, ErrReused
	}
	c := d.current
	released := c != nil && c.released
	wasSettled := c != nil && c.settled
	retain := c != nil && !released && (c.sealed || Valid(in.Attempt) && !completion)
	if retain && in.Identified() {
		c.recording[in.Attempt] = make(chan struct{})
		defer func() {
			d.mu.Lock()
			close(c.recording[in.Attempt])
			delete(c.recording, in.Attempt)
			d.mu.Unlock()
		}()
	}
	d.active++
	d.revision++
	serial := d.revision
	d.mu.Unlock()
	call := &Call{drain: d, cohort: c, intent: in, serial: serial, State: Uncertain}
	if c == nil {
		return call, nil
	}
	if !in.Identified() {
		if retain {
			call.finish(false)
			return nil, ErrReused
		}
		if released {
			call.cohort = nil
		}
		return call, nil
	}
	state := ""
	if retain {
		state = Held
	}
	prev, err := c.journal.Record(in, state)
	if err != nil {
		call.finish(!errors.Is(err, ErrReused))
		return nil, err
	}
	if retain {
		call.finish(false)
		return nil, ErrHeld
	}
	if released && (prev == "" || wasSettled && prev == Held) {
		call.cohort = nil
	}
	call.Prior = prev != "" && prev != Held
	return call, nil
}

func (call *Call) finish(invalid bool) {
	d := call.drain
	d.mu.Lock()
	defer d.mu.Unlock()
	if c := d.current; c != nil {
		if invalid {
			c.invalid = true
		}
		if call.serial <= c.cut {
			c.pending--
		}
	}
	d.active--
	d.revision++
}

func (d *Drain) Armed() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.current != nil
}

// ActiveHandover reports whether this resident still holds an unsettled Manager handover drain.
func (d *Drain) ActiveHandover() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.current != nil && !d.current.settled
}

// BeginStart protects the native side of a session.start. The predecessor
// can still request one after checking its own idle counters.
func (d *Drain) BeginStart(conn string) (func(), bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.connection != conn || d.current != nil && !d.current.released {
		return nil, false
	}
	d.active++
	d.revision++
	c := Call{drain: d, serial: d.revision}
	return func() { c.finish(false) }, true
}

// Dispatch persists ambiguity before allowing a retained request to leave.
func (c *Call) Dispatch() error {
	if c == nil || c.cohort == nil || !c.intent.Identified() {
		return nil
	}
	_, err := c.cohort.journal.Record(c.intent, Uncertain)
	return err
}

// NotSent is called by the dispatch owner before the attempt can be retried.
// A refusal cannot clear a previous dispatch with no result.
func (c *Call) NotSent() {
	if c == nil || c.Prior {
		return
	}
	c.State = Held
	if c.cohort != nil && c.intent.Identified() {
		if _, err := c.cohort.journal.Record(c.intent, notSent); err != nil {
			c.State = Uncertain
		}
	}
}

func (c *Call) Finish() {
	if !c.intent.Identified() {
		c.finish(false)
		return
	}
	d := c.drain
	d.mu.Lock()
	e := c.cohort
	if e == nil && d.current != nil && (!d.current.released || c.serial <= d.current.cut) {
		e = d.current
	}
	if e == nil {
		d.active--
		d.revision++
		d.mu.Unlock()
		return
	}
	d.mu.Unlock()
	_, err := e.journal.Record(c.intent, c.State)
	c.finish(err != nil)
}
