package runnergen

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// Runner is a runner's connection as the host hands it to the Coordinator.
type Runner interface {
	Conn() Conn
	// SetDrain records the outcome of runtime.drain.
	SetDrain(DrainState)
	Call(ctx context.Context, method string, params, out any) error
	// Quiet is the sessions it answers for that run no turn and hold no question: those that can move now.
	Quiet() (live, offline []string)
	// Owns reports a current inventory claim, never a remembered routing fallback.
	Owns(id string) bool
}

// WedgedOfflineAfter is how long a draining runner with zero live sessions (every listed row is offline, or none left)
// may make zero handover progress before RetireEmpty retires it. Longer than noderunner's 10s asideAfter so healthy
// runners always step aside on their own first.
const WedgedOfflineAfter = 30 * time.Second

// offlineRunner is an optional Runner capability reporting that a runner has listed its sessions and every listed
// session is offline (zero live processes or turns).
type offlineRunner interface {
	AllOffline() bool
}

// Coordinator moves a node's sessions from the runners that drain to the current runner of their kind.
type Coordinator struct {
	Moves *Moves
	Logf  func(string, ...any)
	// OnMoved tells the host a session moved, before either runner lists it so: its calls go to the new one at once.
	OnMoved func(id string, from, to Runner)
	// OnBatchMoved switches an offline batch's routing before any of its move reservations are released.
	OnBatchMoved func(ids []string, from, to Runner)
	// Leaving stops a pass at the next handover boundary. The next host takes over the remaining work.
	Leaving func() bool
	// SourceGone verifies that a missing connection cannot still own a native process.
	SourceGone func(kind string, registration int64) bool
	// RetireEmpty, when set, retires a draining runner that holds zero live sessions (AllOffline) yet makes no
	// handover progress for WedgedOfflineAfter (for example an older runner refusing runtime.release on an offline row
	// with stale work metadata).
	RetireEmpty func(Runner)
	// Clock supplies the current time for WedgedOfflineAfter (defaults to time.Now).
	Clock func() time.Time

	pass    sync.Mutex          // one pass at a time
	retries map[string]retry    // background attempts only, owned by Pass
	wedged  map[int64]time.Time // draining runners observed all-offline with zero progress, by registration
}

func (c *Coordinator) leaving() bool { return c.Leaving != nil && c.Leaving() }

// Pass tells each runner to drain or to stop draining (Plan), then moves the quiet sessions of each draining runner
// to its kind's current one, unless the host is about to be replaced (Leaving). A busy session is left for a later pass,
// at its turn's end.
func (c *Coordinator) Pass(ctx context.Context, runners []Runner) {
	c.pass.Lock()
	defer c.pass.Unlock()
	conns := make([]Conn, len(runners))
	bySerial := make(map[int]Runner, len(runners))
	for i, r := range runners {
		conns[i] = r.Conn()
		bySerial[conns[i].Serial] = r
	}
	previous := c.retries
	c.retries = nil
	drain, undrain := Plan(conns)
	for _, list := range []struct {
		serials []int
		role    DrainState
	}{{undrain, Serving}, {drain, Draining}} {
		on := list.role == Draining
		for _, serial := range list.serials {
			r := bySerial[serial]
			conn := r.Conn()
			if err := c.call(ctx, r, "runtime.drain", map[string]bool{"draining": on}, nil); err != nil {
				r.SetDrain(Unconfirmed)
				c.logf("runner %d (%s): drain %v: %v", serial, conn.Kind, on, err)
				continue
			}
			c.logf("runner %d (%s, outdated %v): draining %v", serial, conn.Kind, conn.Outdated, on)
			r.SetDrain(list.role)
		}
	}
	kinds := map[string][]Conn{}
	var draining []Runner
	for i, r := range runners {
		conn := r.Conn()
		conns[i] = conn
		kinds[conn.Kind] = append(kinds[conn.Kind], conn)
		if conn.Drain == Draining {
			draining = append(draining, r)
		}
	}
	slices.SortFunc(draining, func(a, b Runner) int {
		x, y := a.Conn(), b.Conn()
		return cmp.Or(cmp.Compare(x.Kind, y.Kind), y.Born.Compare(x.Born), cmp.Compare(y.Serial, x.Serial))
	})
	unfinished := c.Moves.Unfinished()
	batch := newBatchPeers(ctx)
	c.finish(ctx, conns, bySerial, previous, unfinished, batch, false)
	type drainPass struct {
		source, target Runner
		offline        []string
		keepRunning    bool
	}
	work := make([]drainPass, 0, len(draining))
	for _, r := range draining {
		if c.leaving() {
			return
		}
		from := r.Conn()
		cur, found := Current(kinds[from.Kind])
		if !found {
			work = append(work, drainPass{source: r})
			continue
		}
		if cur.Serial == from.Serial || cur.Drain != Serving {
			continue
		}
		target := bySerial[cur.Serial]
		live, offline := quietSessions(ctx, r)
		moved := c.moveQuiet(ctx, r, target, live, previous)
		work = append(work, drainPass{r, target, offline, moved})
	}
	c.finish(ctx, conns, bySerial, previous, unfinished, batch, true)
	// Exhaust ready live sessions across all kinds before issuing any offline release.
	for i, w := range work {
		if c.leaving() {
			return
		}
		if len(w.offline) == 0 {
			continue
		}
		if from, to := batch(w.source), batch(w.target); from != nil && to != nil {
			work[i].keepRunning = c.moveOffline(ctx, w.source, w.target, from, to, w.offline, previous) || w.keepRunning
			work[i].offline = nil
		}
	}
	for i, w := range work {
		if len(w.offline) != 0 {
			work[i].keepRunning = c.moveQuiet(ctx, w.source, w.target, w.offline, previous) || w.keepRunning
		}
	}
	if c.leaving() {
		return
	}
	now := time.Now()
	if c.Clock != nil {
		now = c.Clock()
	}
	seenDraining := map[int64]bool{}
	for _, w := range work {
		r := w.source
		reg := registration(r.Conn())
		if c.RetireEmpty == nil || reg == 0 {
			continue
		}
		off, ok := r.(offlineRunner)
		if !ok || w.keepRunning || c.Moves.Busy() || !off.AllOffline() {
			delete(c.wedged, reg)
			continue
		}
		seenDraining[reg] = true
		if c.wedged == nil {
			c.wedged = map[int64]time.Time{}
		}
		since, tracked := c.wedged[reg]
		if !tracked {
			c.wedged[reg] = now
			continue
		}
		if now.Sub(since) >= WedgedOfflineAfter {
			c.wedged[reg] = now
			c.RetireEmpty(r)
		}
	}
	for reg := range c.wedged {
		if !seenDraining[reg] {
			delete(c.wedged, reg)
		}
	}
}

func quietSessions(ctx context.Context, r Runner) (live, offline []string) {
	live, offline = r.Quiet()
	if inventory, ok := r.(interface {
		OfflineSessions(context.Context) []string
	}); ok && len(live) != 0 {
		ctx, cancel := context.WithTimeout(ctx, CallWait)
		defer cancel()
		processless := make(map[string]bool)
		for _, id := range inventory.OfflineSessions(ctx) {
			processless[id] = true
		}
		kept := live[:0]
		for _, id := range live {
			if processless[id] {
				offline = append(offline, id)
			} else {
				kept = append(kept, id)
			}
		}
		live = kept
		slices.Sort(offline)
	}
	return live, offline
}

func (c *Coordinator) moveQuiet(ctx context.Context, source, target Runner, ids []string, previous map[string]retry) (moved bool) {
	from, to := source.Conn(), target.Conn()
	pair := handoff{Kind: from.Kind, From: registration(from), To: registration(to)}
	for _, id := range ids {
		if c.leaving() {
			break
		}
		if c.Moves.confirmed(id, pair) && target.Owns(id) || c.deferred(id, pair, previous, source, target) {
			continue
		}
		if err := c.move(ctx, source, target, id); err != nil {
			c.logf("move %s from runner %d to %d: %v", id, from.Serial, to.Serial, err)
			c.failed(id, pair, previous)
		} else {
			moved = true
		}
	}
	return moved
}

// Move moves session id from one runner to another: released by from at its epoch, adopted by to at the next. A
// session that works is refused (agent_busy) and stays; one the new runner does not take goes back to from.
func (c *Coordinator) Move(ctx context.Context, from, to Runner, id string) error {
	// Explicit input bypasses background waits. Never release a pending record twice.
	if p := c.Moves.pending(id); p != nil {
		if p.Kind != to.Conn().Kind {
			return ErrMoving
		}
		return c.recover(ctx, id, p, from, to)
	}
	return c.move(ctx, from, to, id)
}

func (c *Coordinator) move(ctx context.Context, from, to Runner, id string) error {
	source, target := from.Conn(), to.Conn()
	epoch, ok := c.Moves.Begin(id)
	if !ok {
		return nil // another pass moves it
	}
	moved := false
	defer func() {
		if err := c.Moves.end(id, moved, registration(target)); err != nil {
			c.logf("keep the epoch of %s: %v", id, err)
		}
	}()
	var released struct {
		Epoch  int64           `json:"epoch"`
		Record json.RawMessage `json:"record"`
	}
	if err := c.call(ctx, from, "runtime.release", map[string]any{"session_id": id, "epoch": epoch}, &released); err != nil {
		return err
	}
	if released.Epoch != epoch {
		return fmt.Errorf("released at epoch %d, asked at %d", released.Epoch, epoch)
	}
	// Kept before the adoption: a host that goes away meanwhile leaves the record to the next one (finish).
	if err := c.Moves.Released(id, source.Kind, released.Record, registration(source)); err != nil {
		c.logf("keep the record of %s: %v", id, err)
	}
	if err := c.adopt(ctx, to, id, epoch+1, released.Record); err != nil {
		back := c.adopt(context.WithoutCancel(ctx), from, id, epoch, released.Record)
		c.adoptionFailed(id, handoff{Kind: source.Kind, From: registration(source), To: registration(target)}, from, to, err)
		if back != nil {
			return fmt.Errorf("adopt: %w; and taking it back: %v", err, back)
		}
		_ = c.Moves.Back(id)
		return fmt.Errorf("adopt: %w (taken back)", err)
	}
	moved = true
	c.logf("session %s moved from runner %d to %d (epoch %d)", id, from.Conn().Serial, to.Conn().Serial, epoch+1)
	if c.OnMoved != nil {
		c.OnMoved(id, from, to)
	}
	return nil
}

// codeBusy is a driver's refusal to release or adopt a session that works there (harness.ErrBusy).
const codeBusy = "agent_busy"

// adopt gives a released session's record to runner r. One that refuses it as busy and answers for the session has it
// at work already, started there by a message that came before the move: the session is where it belongs and the record
// is the older one. Offered again it would be refused for as long as that runner keeps the session, which for the
// owner's main conversation is for good, and the older generation would never end.
func (c *Coordinator) adopt(ctx context.Context, r Runner, id string, epoch int64, record json.RawMessage) error {
	err := c.call(ctx, r, "runtime.adopt", map[string]any{"session_id": id, "epoch": epoch, "record": record}, nil)
	var refused *rpc.Error
	if errors.As(err, &refused) && refused.Code == codeBusy && r.Owns(id) {
		return nil
	}
	return err
}

// finish gives each move cut after its release (Moves.Unfinished) to the current runner of its kind.
func (c *Coordinator) finish(ctx context.Context, conns []Conn, bySerial map[int]Runner, previous map[string]retry, unfinished map[string]*Pending, batch func(Runner) OfflineRunner, offline bool) {
	groups := make(map[handoff][]string)
	peers := make(map[handoff][2]Runner)
	for _, id := range slices.Sorted(maps.Keys(unfinished)) {
		p := unfinished[id]
		if p.Offline != offline {
			continue
		}
		if c.leaving() {
			return
		}
		var kind []Conn
		var source Runner
		for _, conn := range conns {
			if conn.Kind == p.Kind {
				kind = append(kind, conn)
				if registration(conn) == p.From {
					source = bySerial[conn.Serial]
				}
			}
		}
		cur, found := Current(kind)
		if !found || cur.Drain != Serving {
			continue
		}
		pair := handoff{Kind: p.Kind, From: p.From, To: registration(cur)}
		target := bySerial[cur.Serial]
		if c.deferred(id, pair, previous, source, target) {
			continue
		}
		if p.Offline && batch(target) != nil {
			groups[pair] = append(groups[pair], id)
			peers[pair] = [2]Runner{source, target}
			continue
		}
		if err := c.recover(ctx, id, p, source, target); err != nil && !errors.Is(err, ErrMoving) {
			c.failed(id, pair, previous)
			c.logf("finish the move of %s to runner %d: %v", id, cur.Serial, err)
		}
	}
	for _, pair := range slices.SortedFunc(maps.Keys(groups), func(a, b handoff) int {
		return cmp.Or(cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.To, b.To), cmp.Compare(b.From, a.From))
	}) {
		if c.leaving() {
			return
		}
		source, target := peers[pair][0], peers[pair][1]
		var from OfflineRunner
		if source != nil {
			from = batch(source)
		}
		c.resumeOffline(ctx, source, target, from, batch(target), groups[pair], unfinished, pair, previous)
	}
}

func (c *Coordinator) recover(ctx context.Context, id string, p *Pending, source, target Runner) error {
	if p.Offline && source != nil && registration(source.Conn()) != p.From {
		return ErrMoving
	}
	epoch, ok := c.Moves.begin(id, p)
	if !ok {
		return ErrMoving
	}
	cur := target.Conn()
	pair := handoff{Kind: p.Kind, From: p.From, To: registration(cur)}
	if p.Offline {
		batch := newBatchPeers(ctx)
		var from OfflineRunner
		if source != nil && source.Conn().Serial != cur.Serial {
			from = batch(source)
		}
		entries := []OfflineMove{{ID: id, Epoch: epoch + 1, Record: p.Record, Before: p.Before}}
		released, changed, err := c.commitOffline(ctx, source, target, from, entries, pair)
		var moved []string
		var waits map[string]*adoptionWait
		if len(released) != 0 {
			if to := batch(target); to != nil {
				reply, failure := offlineCall(ctx, to.AdoptOffline, released)
				err = failure
				if err == nil && reply[0].Err != nil && (reply[0].Err.Code != codeBusy || !target.Owns(id)) {
					err = reply[0].Err
				}
			} else {
				err = c.adopt(ctx, target, id, epoch+1, p.Record)
			}
			if err == nil {
				moved = []string{id}
				if c.OnBatchMoved != nil && source != nil && source.Conn().Serial != cur.Serial {
					c.OnBatchMoved(moved, source, target)
				}
			} else {
				waits = map[string]*adoptionWait{id: adoptionWaiting(id, pair, source, target, err)}
			}
		}
		c.completeOffline(entries, moved, changed, waits, cur)
		if err != nil {
			return err
		}
		if len(moved) != 0 {
			return nil
		}
		return ErrMoving
	}
	err := c.adopt(ctx, target, id, epoch+1, p.Record)
	if err != nil {
		c.adoptionFailed(id, pair, source, target, err)
	} else {
		c.logf("session %s: its cut move finished on runner %d (epoch %d)", id, cur.Serial, epoch+1)
	}
	if saveErr := c.Moves.end(id, err == nil, registration(cur)); saveErr != nil {
		c.logf("keep the epoch of %s: %v", id, saveErr)
	}
	return err
}

// Existing runners return plain RPC messages. Classify only the adoption
// response, never a release error or the result of rolling back a failed move.
func (c *Coordinator) adoptionFailed(id string, pair handoff, source, target Runner, err error) {
	wait := adoptionWaiting(id, pair, source, target, err)
	if err := c.Moves.setAdoptionWait(id, c.Moves.waitForAdoption(id), wait); err != nil {
		c.logf("keep the adoption wait of %s: %v", id, err)
	}
}

func adoptionWaiting(id string, pair handoff, source, target Runner, err error) *adoptionWait {
	message := err.Error()
	switch {
	case strings.HasSuffix(message, "not a session to list"):
		return &adoptionWait{Pair: pair, Listed: target.Owns(id), SourceListed: source != nil && source.Owns(id)}
	case strings.Contains(message, ": adopt "+id+": the record is "), strings.Contains(message, ": adopt "+id+": the row is "),
		message == "runtime.adopt: no record", strings.HasPrefix(message, "json: cannot unmarshal "):
		return &adoptionWait{Pair: pair, Manual: true}
	}
	return nil
}

// Active invalidates the old sender's receipt even when it is busy between two passes.
func (c *Coordinator) Active(born time.Time, id string) { c.Moves.active(id, born) }

// CallWait bounds each call to a runner: one that does not answer holds no other kind's generations back.
const CallWait = 15 * time.Second

func (c *Coordinator) call(ctx context.Context, r Runner, method string, params, out any) error {
	ctx, cancel := context.WithTimeout(ctx, CallWait)
	defer cancel()
	return r.Call(ctx, method, params, out)
}

func (c *Coordinator) logf(f string, a ...any) {
	if c.Logf != nil {
		c.Logf(f, a...)
	}
}

// Retry only a still-quiet row of the same pair and epoch. Direct owner input
// uses Move without a delay. Dropping absent rows bounds this to one pass.
type retry struct {
	pair  handoff
	epoch int64
	tries int
	until time.Time
}

func (c *Coordinator) keepRetry(id string, r retry) {
	if c.retries == nil {
		c.retries = make(map[string]retry)
	}
	c.retries[id] = r
}

func (c *Coordinator) deferred(id string, pair handoff, previous map[string]retry, source, target Runner) bool {
	if wait := c.Moves.waitForAdoption(id); wait != nil {
		if wait.Manual {
			return true
		}
		listed, from := target.Owns(id), source != nil && source.Owns(id)
		if wait.Pair != pair || listed && !wait.Listed || from && !wait.SourceListed {
			return false
		}
		// A repeated positive inventory is not a new discovery.
		if !listed && wait.Listed || source != nil && !from && wait.SourceListed {
			next := *wait
			next.Listed = listed
			if source != nil {
				next.SourceListed = from
			}
			if err := c.Moves.setAdoptionWait(id, wait, &next); err != nil {
				c.logf("keep the adoption wait of %s: %v", id, err)
			}
		}
		return true
	}
	r, ok := previous[id]
	if !ok || r.pair != pair || r.epoch != c.Moves.Epoch(id) || r.tries < moveAttempts && !time.Now().Before(r.until) {
		return false
	}
	c.keepRetry(id, r)
	return true
}

const moveAttempts = 8

func (c *Coordinator) failed(id string, pair handoff, previous map[string]retry) {
	e := c.Moves.Epoch(id)
	tries := 1
	if r := previous[id]; r.pair == pair && r.epoch == e {
		tries = r.tries + 1
	}
	if tries == moveAttempts {
		c.logf("session %s: automatic handoff paused after %d attempts; waiting for a new quiet boundary or runner generation", id, tries)
	}
	delay := min(30*time.Second, time.Second<<tries)
	c.keepRetry(id, retry{pair, e, tries, time.Now().Add(delay)})
}
