package runnergen

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"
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

// ownershipEpochRunner is an optional Runner capability reporting whether the runner supports the ownership_epoch
// handover RPCs (prepare_release, seal, prepare_adopt, ownership, writer). Unimplemented runners default to true.
type ownershipEpochRunner interface {
	SupportsOwnershipEpoch() bool
}

func supportsOwnershipEpoch(r Runner) bool {
	if cap, ok := r.(ownershipEpochRunner); ok {
		return cap.SupportsOwnershipEpoch()
	}
	return true
}

// Coordinator moves a node's sessions from the runners that drain to the current runner of their kind.
type Coordinator struct {
	Moves *Moves
	Logf  func(string, ...any)
	// ListedOwner identifies an active third runner when retiring a stale copy.
	ListedOwner func(string) int64
	// OnMoved tells the host a session moved, before either runner lists it so: its calls go to the new one at once.
	OnMoved func(id string, from, to Runner)
	// OnBatchMoved switches an offline batch's routing before any of its move reservations are released.
	OnBatchMoved func(ids []string, from, to Runner)
	// OnAbsent clears a stale session row from a predecessor's host inventory when the runner reports not_found.
	OnAbsent func(id string, from Runner)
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
	retries map[retryKey]retry  // background attempts only, owned by Pass, keyed per (session, source)
	wedged  map[int64]time.Time // draining runners observed all-offline with zero progress, by registration
}

func (c *Coordinator) leaving() bool { return c.Leaving != nil && c.Leaving() }

// Pass tells each runner to drain or to stop draining (Plan), then moves the quiet sessions of each draining runner
// to its kind's current one, unless the host is about to be replaced (Leaving). A busy session is left for a later pass,
// at its turn's end.
func (c *Coordinator) Pass(ctx context.Context, runners []Runner) {
	c.pass.Lock()
	defer c.pass.Unlock()
	var conns []Conn
	var bySerial map[int]Runner
	var unfinished map[string]*Pending
	previous := c.retries
	if !c.Moves.changeRoles(func() {
		unfinished = c.Moves.Unfinished()
		conns, bySerial = c.assignRoles(ctx, runners, unfinished, previous)
	}) {
		return
	}
	c.retries = nil
	for id, p := range unfinished {
		if c.parked(id, p, previous) {
			key := retryKey{id: id, from: p.From}
			c.keepRetry(key, previous[key])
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
		live, offline := c.quietSessions(ctx, r)
		var moved bool
		if supportsOwnershipEpoch(target) {
			moved = c.moveQuiet(ctx, r, target, live, previous, batch)
		}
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
		from, fromErr := batch(w.source)
		to, toErr := batch(w.target)
		if fromErr != nil || toErr != nil {
			work[i].offline = nil
			work[i].keepRunning = true
			continue
		}
		if from != nil && to != nil {
			work[i].keepRunning = c.moveOffline(ctx, w.source, w.target, from, to, w.offline, previous) || w.keepRunning
			work[i].offline = nil
		}
	}
	for i, w := range work {
		if len(w.offline) != 0 && supportsOwnershipEpoch(w.target) {
			work[i].keepRunning = c.moveQuiet(ctx, w.source, w.target, w.offline, previous, batch) || w.keepRunning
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

// A session that exhausted automatic recovery keeps its own fence
// without forcing the entire kind to stay on an outdated build.
func (c *Coordinator) parked(id string, p *Pending, previous map[retryKey]retry) bool {
	if c.Moves.waitForAdoption(id) != nil {
		return true
	}
	r := previous[retryKey{id: id, from: p.From}]
	return r.tries >= moveAttempts && r.pair.To == p.To && r.epoch == c.Moves.Epoch(id)
}

func (c *Coordinator) assignRoles(ctx context.Context, runners []Runner, unfinished map[string]*Pending, previous map[retryKey]retry) ([]Conn, map[int]Runner) {
	conns := make([]Conn, len(runners))
	bySerial := make(map[int]Runner, len(runners))
	for i, r := range runners {
		conns[i] = r.Conn()
		bySerial[conns[i].Serial] = r
	}
	// Keep the journaled target as the state writer through adoption,
	// even when the installed build changes during a rollback.
	for _, id := range slices.Sorted(maps.Keys(unfinished)) {
		p := unfinished[id]
		if previous != nil && c.parked(id, p, previous) {
			continue
		}
		if p.To == 0 || !slices.ContainsFunc(conns, func(r Conn) bool { return r.Kind == p.Kind && registration(r) == p.To }) {
			continue
		}
		for i, r := range conns {
			if r.Kind == p.Kind {
				conns[i].Outdated = registration(r) != p.To
			}
		}
	}
	drain, undrain := Plan(conns)
	blocked := map[string]bool{}
	for _, list := range []struct {
		serials []int
		role    DrainState
	}{{undrain, Serving}, {drain, Draining}} {
		on := list.role == Draining
		for _, serial := range list.serials {
			r := bySerial[serial]
			conn := r.Conn()
			if on && blocked[conn.Kind] {
				continue
			}
			if err := c.call(ctx, r, "runtime.drain", map[string]bool{"draining": on}, nil); err != nil {
				r.SetDrain(Unconfirmed)
				if !on {
					blocked[conn.Kind] = true
				}
				c.logf("runner %d (%s): drain %v: %v", serial, conn.Kind, on, err)
				continue
			}
			c.logf("runner %d (%s, outdated %v): draining %v", serial, conn.Kind, conn.Outdated, on)
			r.SetDrain(list.role)
		}
	}

	return conns, bySerial
}

func (c *Coordinator) quietSessions(ctx context.Context, r Runner) (live, offline []string) {
	live, offline = r.Quiet()
	// A source that now lists the session offline can release it again.
	// Leave unchanged live rows out of both discovery and release RPCs.
	if !supportsOwnershipEpoch(r) {
		reg := registration(r.Conn())
		live = slices.DeleteFunc(live, func(id string) bool { return c.Moves.releasePaused(id, reg) })
	}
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

func (c *Coordinator) moveQuiet(ctx context.Context, source, target Runner, ids []string, previous map[retryKey]retry, batch batchLookup) (moved bool) {
	from, to := source.Conn(), target.Conn()
	pair := handoff{Kind: from.Kind, From: registration(from), To: registration(to)}
	for _, id := range ids {
		if c.leaving() {
			break
		}
		if c.Moves.Moving(id) || c.Moves.confirmed(id, pair) && target.Owns(id) || c.deferred(id, pair, previous, source, target) {
			continue
		}
		if err := c.moveWithBatch(ctx, source, target, id, batch); err != nil {
			c.logf("move %s from runner %d to %d: %v", id, from.Serial, to.Serial, err)
			paused := c.failed(id, pair, previous)
			if busy, ok := errors.AsType[*legacyReleaseBusy](err); paused && ok {
				c.pauseLegacyRelease(id, source, pair.From, busy.epoch)
			}
		} else {
			moved = true
		}
	}
	return moved
}

// A busy live source retains its session. Replacing the host or the
// destination does not make that same native session releasable.
func (c *Coordinator) pauseLegacyRelease(id string, source Runner, from, epoch int64) {
	live, _ := source.Quiet()
	if from == 0 || !slices.Contains(live, id) {
		return
	}
	if err := c.Moves.pauseRelease(id, from, epoch); err != nil {
		c.logf("session %s: save legacy release wait: %v", id, err)
		return
	}
	delete(c.retries, retryKey{id: id, from: from})
}

// Move bypasses background waits for explicit input. A pending transfer
// resumes at the journaled phase, including after a host replacement.
func (c *Coordinator) Move(ctx context.Context, from, to Runner, id string) error {
	if p := c.Moves.pending(id); p != nil {
		if p.Kind != to.Conn().Kind {
			return ErrMoving
		}
		return c.recover(ctx, id, p, from, to)
	}
	return c.move(ctx, from, to, id)
}

// codeBusy is a driver's refusal to release or adopt a session that works there (harness.ErrBusy).
const codeBusy = "agent_busy"

// adopt recovers legacy released records. Busy alone proves no epoch.
func (c *Coordinator) adopt(ctx context.Context, r Runner, id string, epoch int64, record json.RawMessage) error {
	return c.confirm(ctx, r, "runtime.adopt", id, epoch, record)
}

// Resume lets explicit input reconcile a parked handoff. A concurrent
// move still owns its reservation, so Wait must complete before routing.
func (c *Coordinator) Resume(ctx context.Context, id string, runners []Runner) error {
	p := c.Moves.pending(id)
	if p == nil {
		return nil
	}
	var conns []Conn
	bySerial := make(map[int]Runner)
	for _, r := range runners {
		conn := r.Conn()
		conns = append(conns, conn)
		bySerial[conn.Serial] = r
	}
	source, target := recoveryPeers(p, conns, bySerial)
	if target == nil && p.To != 0 {
		if !c.Moves.changeRoles(func() {
			if c.Moves.pending(id) == p {
				conns, bySerial = c.assignRoles(ctx, runners, map[string]*Pending{id: p}, nil)
				source, target = recoveryPeers(p, conns, bySerial)
			}
		}) {
			return ErrMoving
		}
	}
	if target == nil {
		return ErrMoving
	}
	return c.recover(ctx, id, p, source, target)
}

func recoveryPeers(p *Pending, conns []Conn, bySerial map[int]Runner) (Runner, Runner) {
	var kind []Conn
	var source, target Runner
	for _, conn := range conns {
		if conn.Kind != p.Kind {
			continue
		}
		kind = append(kind, conn)
		if p.To != 0 && registration(conn) == p.To {
			target = bySerial[conn.Serial]
		}
		if registration(conn) == p.From {
			source = bySerial[conn.Serial]
		}
	}
	if target == nil {
		cur, found := Current(kind)
		if !found {
			return nil, nil
		}
		target = bySerial[cur.Serial]
	}
	if target.Conn().Drain != Serving || source != nil && source.Conn().Serial != target.Conn().Serial && source.Conn().Drain != Draining {
		return nil, nil
	}
	return source, target
}

// finish gives each move cut after its release (Moves.Unfinished) to the current runner of its kind.
func (c *Coordinator) finish(ctx context.Context, conns []Conn, bySerial map[int]Runner, previous map[retryKey]retry, unfinished map[string]*Pending, batch batchLookup, offline bool) {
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
		source, target := recoveryPeers(p, conns, bySerial)
		if target == nil {
			continue
		}
		if !p.Offline && !supportsOwnershipEpoch(target) {
			continue
		}
		cur := target.Conn()
		pair := handoff{Kind: p.Kind, From: p.From, To: registration(cur)}
		if c.deferred(id, pair, previous, source, target) {
			continue
		}
		if p.Offline && (p.To == 0 || p.To == pair.To) {
			toBatch, berr := batch(target)
			if berr != nil {
				c.failed(id, pair, previous)
				c.logf("finish the move of %s to runner %d: %v", id, cur.Serial, berr)
				continue
			}
			if toBatch != nil {
				groups[pair] = append(groups[pair], id)
				peers[pair] = [2]Runner{source, target}
				continue
			}
		}
		if err := c.recoverWithBatch(ctx, id, p, source, target, batch); err != nil && !errors.Is(err, ErrMoving) {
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
			var fromErr error
			from, fromErr = batch(source)
			if fromErr != nil {
				for _, id := range groups[pair] {
					c.failed(id, pair, previous)
				}
				c.logf("runner handoff (%s): query source offline capability: %v", pair.Kind, fromErr)
				continue
			}
		}
		toBatch, toErr := batch(target)
		if toErr != nil || toBatch == nil {
			if toErr != nil {
				for _, id := range groups[pair] {
					c.failed(id, pair, previous)
				}
				c.logf("runner handoff (%s): query target offline capability: %v", pair.Kind, toErr)
			}
			continue
		}
		c.resumeOffline(ctx, source, target, from, toBatch, groups[pair], unfinished, pair, previous)
	}
}

func (c *Coordinator) recover(ctx context.Context, id string, p *Pending, source, target Runner) error {
	return c.recoverWithBatch(ctx, id, p, source, target, nil)
}

func (c *Coordinator) recoverWithBatch(ctx context.Context, id string, p *Pending, source, target Runner, batch batchLookup) error {
	if target.Conn().Drain != Serving {
		return ErrMoving
	}
	if (p.Offline || p.Epoch != 0) && source != nil && registration(source.Conn()) != p.From {
		return ErrMoving
	}
	curEpoch, tok, ok := c.Moves.beginToken(id, p)
	if !ok {
		return ErrMoving
	}
	defer c.Moves.releaseToken(id, tok)
	if p.Epoch != 0 {
		return c.transfer(ctx, id, p, source, target)
	}
	cur := target.Conn()
	pair := handoff{Kind: p.Kind, From: p.From, To: registration(cur)}
	if batch == nil {
		batch = newBatchPeers(ctx)
	}
	if p.Offline {
		if p.To != 0 && p.To != pair.To {
			if c.SourceGone == nil || !c.SourceGone(p.Kind, p.To) {
				return ErrMoving
			}
			next := *p
			next.To = pair.To
			if err := c.Moves.storeLive(id, &next, false); err != nil {
				return err
			}
		}
		var from OfflineRunner
		if source != nil && source.Conn().Serial != cur.Serial {
			var fromErr error
			from, fromErr = batch(source)
			if fromErr != nil {
				return fromErr
			}
		}
		entries := []OfflineMove{{ID: id, Epoch: curEpoch + 1, Record: p.Record, Before: p.Before}}
		released, changed, err := c.commitOffline(ctx, source, target, from, entries, pair)
		var moved []string
		var waits map[string]*adoptionWait
		if len(released) != 0 {
			to, toErr := batch(target)
			if toErr != nil {
				err = toErr
			} else if to != nil {
				reply, failure := offlineCall(ctx, to.AdoptOffline, released)
				err = failure
				if err == nil && c.retainedWriter(ctx, target, reply[0], pair) {
					return nil
				}
				if err == nil && reply[0].Err != nil {
					err = reply[0].Err
				}
			} else {
				err = c.adopt(ctx, target, id, curEpoch+1, p.Record)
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
		saveErr := c.completeOffline(entries, moved, changed, waits, cur, pair, nil, false)
		if err != nil {
			return err
		}
		if saveErr != nil {
			return saveErr
		}
		if len(moved) != 0 {
			return nil
		}
		return ErrMoving
	}
	if !supportsOwnershipEpoch(target) {
		return ErrMoving
	}
	if p.To != 0 && p.To != pair.To {
		if c.SourceGone == nil || !c.SourceGone(p.Kind, p.To) {
			return ErrMoving
		}
		next := *p
		next.To = pair.To
		next.Before = nil
		if err := c.Moves.storeLive(id, &next, false); err != nil {
			return err
		}
		p = &next
	}
	var toBatch OfflineRunner
	if p.LegacySource || p.Before != nil {
		var berr error
		toBatch, berr = batch(target)
		if berr != nil {
			return berr
		}
	}
	if p.LegacySource && p.Before == nil && toBatch != nil {
		before, retained, err := c.observeLegacyTarget(ctx, id, curEpoch, pair, source, target, toBatch)
		if err != nil {
			return err
		}
		if retained {
			return nil
		}
		next := *p
		next.Before = before
		p = &next
	}
	return c.finishLegacyAdoption(ctx, id, curEpoch, p, source, target, toBatch)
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

// Active reopens release on the reporting source without displacing a committed owner.
func (c *Coordinator) Active(born time.Time, id string) {
	if err := c.Moves.active(id, born); err != nil {
		c.logf("session %s: record predecessor activity: %v", id, err)
	}
}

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
// uses Move without a delay. Keying by (session, source) prevents duplicate rows
// across multiple draining predecessors from resetting each other's retry cap.
type retryKey struct {
	id   string
	from int64
}

type retry struct {
	pair  handoff
	epoch int64
	tries int
	until time.Time
}

func (c *Coordinator) keepRetry(key retryKey, r retry) {
	if c.retries == nil {
		c.retries = make(map[retryKey]retry)
	}
	c.retries[key] = r
}

func (c *Coordinator) deferred(id string, pair handoff, previous map[retryKey]retry, source, target Runner) bool {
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
	key := retryKey{id: id, from: pair.From}
	r, ok := previous[key]
	if !ok || r.pair != pair || r.epoch != c.Moves.Epoch(id) || r.tries < moveAttempts && !time.Now().Before(r.until) {
		return false
	}
	c.keepRetry(key, r)
	return true
}

const moveAttempts = 8

// failed reports whether this attempt exhausted the background budget.
func (c *Coordinator) failed(id string, pair handoff, previous map[retryKey]retry) bool {
	e := c.Moves.Epoch(id)
	key := retryKey{id: id, from: pair.From}
	tries := 1
	if r := previous[key]; r.pair == pair && r.epoch == e {
		tries = r.tries + 1
	}
	if tries == moveAttempts {
		c.logf("session %s: automatic handoff paused after %d attempts; waiting for a quiet boundary, explicit input or a change of the blocking runner", id, tries)
	}
	delay := min(30*time.Second, time.Second<<tries)
	c.keepRetry(key, retry{pair, e, tries, time.Now().Add(delay)})
	return tries == moveAttempts
}
