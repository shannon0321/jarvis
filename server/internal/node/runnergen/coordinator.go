package runnergen

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// Runner is a runner's connection as the host hands it to the Coordinator.
type Runner interface {
	Conn() Conn
	// SetDraining records what the runner was told (runtime.drain).
	SetDraining(bool)
	Call(ctx context.Context, method string, params, out any) error
	// Quiet is the sessions it answers for that run no turn and hold no question: those that can move now.
	Quiet() []string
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
	// Leaving says that the host is about to be replaced: a pass moves nothing more. A computer keeps hundreds of quiet
	// sessions and moves them one after the other, for minutes, and the host's exec waits for the move under way. The
	// next host moves them; a message still moves its own session (Move).
	Leaving func() bool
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
	c.finish(ctx, conns, bySerial, previous)
	drain, undrain := Plan(conns)
	for _, list := range []struct {
		serials []int
		on      bool
	}{{undrain, false}, {drain, true}} {
		for _, serial := range list.serials {
			r := bySerial[serial]
			conn := r.Conn()
			if err := c.call(ctx, r, "runtime.drain", map[string]bool{"draining": list.on}, nil); err != nil {
				c.logf("runner %d (%s): drain %v: %v", serial, conn.Kind, list.on, err)
				continue
			}
			c.logf("runner %d (%s, outdated %v): draining %v", serial, conn.Kind, conn.Outdated, list.on)
			r.SetDraining(list.on)
		}
	}
	kinds := map[string][]Conn{}
	for _, r := range runners {
		kinds[r.Conn().Kind] = append(kinds[r.Conn().Kind], r.Conn())
	}
	now := time.Now()
	if c.Clock != nil {
		now = c.Clock()
	}
	seenDraining := map[int64]bool{}
	for _, r := range runners {
		from := r.Conn()
		if !from.Draining {
			continue
		}
		moved := false
		if cur, found := Current(kinds[from.Kind]); found {
			if cur.Serial == from.Serial || cur.Draining {
				continue
			}
			moved = c.moveQuiet(ctx, r, bySerial[cur.Serial], previous)
		}
		if c.leaving() {
			return
		}
		reg := registration(from)
		if c.RetireEmpty == nil || reg == 0 {
			continue
		}
		off, ok := r.(offlineRunner)
		if !ok || moved || c.Moves.Busy() || !off.AllOffline() {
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

func (c *Coordinator) moveQuiet(ctx context.Context, source, target Runner, previous map[string]retry) (moved bool) {
	from, to := source.Conn(), target.Conn()
	pair := handoff{Kind: from.Kind, From: registration(from), To: registration(to)}
	for _, id := range source.Quiet() {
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
func (c *Coordinator) finish(ctx context.Context, conns []Conn, bySerial map[int]Runner, previous map[string]retry) {
	for id, p := range c.Moves.Unfinished() {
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
		if !found {
			continue
		}
		pair := handoff{Kind: p.Kind, From: p.From, To: registration(cur)}
		target := bySerial[cur.Serial]
		if c.deferred(id, pair, previous, source, target) {
			continue
		}
		if err := c.recover(ctx, id, p, source, target); err != nil && !errors.Is(err, ErrMoving) {
			c.failed(id, pair, previous)
			c.logf("finish the move of %s to runner %d: %v", id, cur.Serial, err)
		}
	}
}

func (c *Coordinator) recover(ctx context.Context, id string, p *Pending, source, target Runner) error {
	epoch, ok := c.Moves.begin(id, p)
	if !ok {
		return ErrMoving
	}
	cur := target.Conn()
	err := c.adopt(ctx, target, id, epoch+1, p.Record)
	if err != nil {
		c.adoptionFailed(id, handoff{Kind: p.Kind, From: p.From, To: registration(cur)}, source, target, err)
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
	var wait *adoptionWait
	message := err.Error()
	switch {
	case strings.HasSuffix(message, "not a session to list"):
		wait = &adoptionWait{Pair: pair, Listed: target.Owns(id), SourceListed: source != nil && source.Owns(id)}
	case strings.Contains(message, ": adopt "+id+": the record is "), strings.Contains(message, ": adopt "+id+": the row is "),
		message == "runtime.adopt: no record", strings.HasPrefix(message, "json: cannot unmarshal "):
		wait = &adoptionWait{Pair: pair, Manual: true}
	}
	if err := c.Moves.setAdoptionWait(id, c.Moves.waitForAdoption(id), wait); err != nil {
		c.logf("keep the adoption wait of %s: %v", id, err)
	}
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
