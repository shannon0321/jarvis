// Package heldbox owns the devices manager’s held-message queues.
package heldbox

import (
	"cmp"
	"context"
	"encoding/json"
	"slices"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// Operation is a durable held message. Its call is kept opaque and read from the store on delivery.
type Operation struct {
	Seq              int64
	OpID             string
	MachineID        string
	SessionID        string
	Call             json.RawMessage
	Lang             string
	State            string
	Failure          string
	Error            string
	SentAt           time.Time
	HeldAt           time.Time
	TriedAt          time.Time
	Attempts         int
	Text             string
	Images           int
	CredentialID     string
	Interaction      bool
	OwnerInteraction bool
}

const (
	stateWaiting = "waiting"
	stateSending = "sending"
	stateFailed  = "failed"

	failureUnclear     = "unclear"
	failureRefused     = "refused"
	failureExpired     = "expired"
	failureUnconfirmed = "unconfirmed"
	failureSignedOut   = "signed_out"
)

// Store persists held messages and fences delivery writes by the claimed attempt.
type Store interface {
	Put(context.Context, Operation) (Operation, bool, error)
	Lookup(ctx context.Context, machine, session, id string) (Operation, bool, error)
	List(context.Context) ([]Operation, error)
	Recover(context.Context) (int64, error)
	Claim(ctx context.Context, seq int64, at time.Time) (Operation, bool, error)
	SettleHeldOperation(ctx context.Context, seq int64, from, state, failure, reason string) (bool, error)
	SettleHeldTry(ctx context.Context, seq int64, attempts int, state, failure, reason string) (bool, error)
	DeleteHeldTry(ctx context.Context, seq int64, attempts int) (bool, error)
	ConfirmHeldOperation(ctx context.Context, seq int64) (bool, error)
	DiscardHeldTry(ctx context.Context, seq int64, attempts int) (bool, error)
	RetryHeldOperation(ctx context.Context, seq int64, at time.Time) (ok, check bool, err error)
	RenewHeldOperation(ctx context.Context, seq int64, at time.Time) (bool, error)
	DeleteHeldOperation(ctx context.Context, seq int64, states ...string) (bool, error)
	DeleteUnsure(ctx context.Context, machine, session, id string) (bool, error)
}

type Clock interface{ Now() time.Time }

// Machine is the held queue's view of a node connection and its session readiness.
type Machine interface {
	Availability(session string) (listed time.Time, ready bool)
	InteractionPending(session string) bool
	SessionWorking(session string) bool
	SessionsRevision() uint64
	Echo(ctx context.Context, session, id string) (proto.SessionEchoState, error)
}

type Dependencies struct {
	Store        Store
	Clock        Clock
	Machine      func(id string) Machine
	Dispatch     func(func())
	AdmitAttempt func(context.Context, string, string) (context.Context, func(), error)
	Changed      func(machine string)
	Deliver      func(ctx context.Context, raw json.RawMessage, lang string, checkUnseen bool) (Outcome, string)
	Logf         func(format string, args ...any)
}

func New(deps Dependencies) *Book {
	return &Book{
		store: deps.Store, clock: deps.Clock, machine: deps.Machine, dispatch: deps.Dispatch,
		changed: deps.Changed, deliver: deps.Deliver, logf: deps.Logf, admitAttempt: deps.AdmitAttempt,
	}
}

const (
	expiry       = 24 * time.Hour
	SendTimeout  = 5 * time.Minute
	storeWait    = 5 * time.Second
	LoadBackoff  = 5 * time.Second
	blockedRenew = time.Hour
	checkWait    = 20 * time.Second
	CheckTries   = 3
	PerSession   = 50
	maxBytes     = 16 << 20
)

// Error is a held queue rejection. The caller supplies the localized response.
type Error string

const (
	ErrSendingNow Error = "held message is busy"
	ErrStore      Error = "held message store failed"
	ErrSignedOut  Error = "held message sender signed out"
	ErrFull       Error = "held session queue is full"
)

func (e Error) Error() string { return string(e) }

// heldRow is one held message as the manager has it.
type heldRow struct {
	Operation
	// busy: the owner's Retry or Delete, or its expiry, is writing it now; it and the later ones of its session wait
	// until that is done.
	busy bool
	// checked: the connection (its start) on which the session's transcript was read for this one, which may have
	// arrived: one read per connection.
	checked time.Time
	// checking: its transcript is being read (heldCheck): it holds the later ones back and a Retry answers 409; a Delete
	// may go (the read's own writes then find nothing). failedReads: reads that failed in a row (since its last Retry).
	checking    bool
	failedReads int
	// stale: the store still has it as being sent, while what was decided of it here is its state (a write after
	// its try failed, or a claim whose answer was lost). It holds the later ones of its session back until heldRepair
	// writes it. staleOwn: this manager made that try, so nobody else is sending it.
	stale, staleOwn bool
	// waitIdle: the node refused an earlier send as busy with nothing written; wait until the session is idle.
	waitIdle bool
}

// newHeldRow is op as the manager keeps it: what its row shows, not its call (pictures up to maxBytes), which is
// read from the store when it goes.
func newHeldRow(op Operation) *heldRow {
	op.Call = nil
	return &heldRow{Operation: op, waitIdle: op.OwnerInteraction}
}

// unclear: a try of it may have arrived; the later ones of its session wait behind it.
func (r *heldRow) unclear() bool { return r.State == stateFailed && r.Failure == failureUnclear }

// checkFirst reports whether the owner retried an unclear send. The node's echo evidence decides whether it
// arrived, can be sent again, or still needs the owner's decision.
func (r *heldRow) checkFirst() bool { return r.State == stateWaiting && r.Failure == failureUnclear }

// awaitsOwner: it may have arrived (unclear, unconfirmed): the owner decides, and the later ones of its session wait
// behind it.
func (r *heldRow) awaitsOwner() bool {
	return r.State == stateFailed && (r.Failure == failureUnclear || r.Failure == failureUnconfirmed)
}

// taken: something writes it now (the owner's change, the expiry, the repair) or reads its transcript: the later ones
// of its session wait, and nothing else picks it.
func (r *heldRow) taken() bool { return r.busy || r.checking }

// expired reports whether a message has waited long enough for Expire to fail it.
func (r *heldRow) expired(now time.Time) bool {
	return !r.Interaction && now.Sub(r.HeldAt) >= expiry
}

// Book owns the held messages, read from the store once and kept in step with it.
type Book struct {
	store        Store
	clock        Clock
	machine      func(string) Machine
	dispatch     func(func())
	admitAttempt func(context.Context, string, string) (context.Context, func(), error)
	deliver      func(context.Context, json.RawMessage, string, bool) (Outcome, string)
	changed      func(string)
	logf         func(string, ...any)

	loading chan struct{} // closed after the in-flight load publishes its result
	mu      sync.Mutex
	loaded  bool
	failed  time.Time             // when the last load failed (LoadBackoff)
	ctx     context.Context       // the deliveries' (heldLoop's); nil before it runs
	rows    map[string][]*heldRow // by machine, in the order they were held
	revoked map[string]bool       // credentials this manager was told were signed out
	// sending: the sessions (machine + "/" + session) a delivery runs in: one at a time each.
	sending map[string]bool
	// gone: messages sent whose row the store kept (its delete failed), by seq, with the attempts of that try:
	// heldRepair deletes them.
	gone map[int64]int
	// unsure: holds the store may have kept though neither its answer nor a look-up said so: the app was told they
	// failed, so heldRepair drops them (untried, waiting) unless held here since.
	unsure map[heldKey]bool
	// holding: holds of a key under way (hold), which the repair leaves alone; repairing: unsure keys the repair is
	// deleting now, closed when done, which a hold of that key waits for.
	holding   map[heldKey]int
	repairing map[heldKey]chan struct{}
}

// heldKey names a held message: its machine, session and client_msg_id.
type heldKey struct{ machine, session, id string }

// storeContext bounds one store write, which goes on when ctx ended (what was decided is kept).
func storeContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), storeWait)
}

// Load reads the held messages once, after failing as unclear what a stopped manager left being sent; false
// while they cannot be read (nothing is held then: a send fails as before).
func (h *Book) Load(ctx context.Context) bool {
	// Read, or failed a moment ago (every holdable send asks: they must not wait on a store that is down, one after
	// another).
	st := h.store
	if st == nil {
		return false
	}
	h.mu.Lock()
	for h.loading != nil && !h.loaded {
		done := h.loading
		h.mu.Unlock()
		<-done
		h.mu.Lock()
	}
	if h.loaded || !h.failed.IsZero() && h.clock.Now().Sub(h.failed) < LoadBackoff {
		loaded := h.loaded
		h.mu.Unlock()
		return loaded
	}
	done := make(chan struct{})
	h.loading = done
	h.mu.Unlock()
	defer func() {
		h.mu.Lock()
		h.loading = nil
		close(done)
		h.mu.Unlock()
	}()
	fail := func(err error) bool {
		h.logf("held messages: %v", err)
		h.mu.Lock()
		h.failed = h.clock.Now()
		h.mu.Unlock()
		return false
	}
	sctx, cancel := storeContext(ctx)
	defer cancel()
	// Nothing of this manager's is being sent before the load: every row left sending is a stopped manager's.
	if n, err := st.Recover(sctx); err != nil {
		return fail(err)
	} else if n > 0 {
		h.logf("held messages: %d left being sent by a stopped manager, marked unclear", n)
	}
	ops, err := st.List(sctx)
	if err != nil {
		return fail(err)
	}
	rows := map[string][]*heldRow{}
	for _, op := range ops {
		rows[op.MachineID] = append(rows[op.MachineID], newHeldRow(op))
	}
	machines := make([]string, 0, len(rows))
	for machine := range rows {
		machines = append(machines, machine)
	}
	h.mu.Lock()
	h.rows, h.sending, h.gone, h.unsure, h.loaded = rows, map[string]bool{}, map[int64]int{}, map[heldKey]bool{}, true
	h.holding, h.repairing = map[heldKey]int{}, map[heldKey]chan struct{}{}
	h.mu.Unlock()
	for _, machine := range machines { // rows drawn before the load showed none
		h.changed(machine)
	}
	return true
}

// Run loads, repairs and dispatches held messages until ctx ends.
func (h *Book) Run(ctx context.Context, tick time.Duration) {
	if h.store == nil {
		return
	}
	h.mu.Lock()
	h.ctx = ctx
	h.mu.Unlock()
	t := time.NewTicker(tick)
	defer t.Stop()
	for {
		if h.Load(ctx) {
			h.Repair(ctx)
			h.failRevoked(ctx)
			h.Expire(ctx)
			h.WakeAll()
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Idle reports whether every scheduled session delivery has stopped.
func (h *Book) Idle() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.sending) == 0
}

// WakeAll considers the queues of all machines.
func (h *Book) WakeAll() {
	h.mu.Lock()
	machines := make([]string, 0, len(h.rows))
	for machine := range h.rows {
		machines = append(machines, machine)
	}
	h.mu.Unlock()
	for _, machine := range machines {
		h.wake(machine)
	}
}

// Behind reports whether the input has already been held or would overtake a queued message.
func (h *Book) Behind(machine, session, id string, ownerInteraction bool) (held, blocked bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, r := range h.rows[machine] {
		if r.SessionID != session || ownerInteraction && !r.OwnerInteraction {
			continue
		}
		if r.OpID == id {
			return true, blocked
		}
		if r.State != stateFailed || r.awaitsOwner() || r.taken() || r.stale {
			blocked = true
		}
	}
	return false, blocked
}

// Hold records one input and returns its visible row after persistence.
func (h *Book) Hold(ctx context.Context, machine, session, id string, lang i18n.Lang, computer func() string, encode func() ([]byte, error)) (*proto.UndeliveredMessage, error) {
	if !h.Load(ctx) {
		return nil, nil
	}
	key := heldKey{machine, session, id}
	h.mu.Lock()
	for ch := h.repairing[key]; ch != nil; ch = h.repairing[key] {
		// The repair deletes this key's row the store may have kept unsure: held after that, never before it.
		h.mu.Unlock()
		wctx, cancel := storeContext(ctx)
		select {
		case <-ch:
		case <-wctx.Done():
		}
		cancel()
		h.mu.Lock()
		if wctx.Err() != nil && h.repairing[key] == ch {
			h.mu.Unlock()
			return nil, nil
		}
	}
	h.holding[key]++ // the repair leaves this key alone meanwhile
	defer func() {
		h.mu.Lock()
		if h.holding[key]--; h.holding[key] <= 0 {
			delete(h.holding, key)
		}
		h.mu.Unlock()
	}()
	n, known := 0, false
	for _, r := range h.rows[machine] {
		if r.SessionID == session {
			n, known = n+1, known || r.OpID == id
		}
	}
	h.mu.Unlock()
	if !known && n >= PerSession {
		h.logf("[%s] %s: a message not held: %d held there already", machine, session, n)
		return nil, ErrFull
	}
	raw, err := encode()
	if err != nil || len(raw) > maxBytes {
		h.logf("[%s] %s: a message too large to hold (%d bytes)", machine, session, len(raw))
		return nil, nil
	}
	now := h.clock.Now().UTC()
	sctx, cancel := storeContext(ctx)
	defer cancel()
	st := h.store
	op, fresh, err := st.Put(sctx, Operation{OpID: id, MachineID: machine,
		SessionID: session, Call: raw, Lang: string(lang), SentAt: now, HeldAt: now})
	if err != nil {
		// It may be kept all the same (the answer lost after the commit): one look by its key decides, else a row the
		// app was told failed would go after the next start, maybe after the owner sent it again.
		lctx, lcancel := storeContext(ctx)
		kept, found, lerr := st.Lookup(lctx, machine, session, id)
		lcancel()
		if lerr != nil { // it may be kept, and the app is told it failed: heldRepair drops it unless held since
			h.mu.Lock()
			h.unsure[key] = true
			h.mu.Unlock()
		}
		if lerr != nil || !found {
			h.logf("[%s] %s: a message could not be held: %v", machine, session, err)
			return nil, nil
		}
		h.logf("[%s] %s: a message was held, though its store said %v", machine, session, err)
		op, fresh = kept, true
	}
	// A visible card has its own release signal. If the native wait was
	// invisible to the manager, the next idle turn is the safe boundary.
	row := newHeldRow(op)
	if m := h.machine(machine); row.OwnerInteraction && m != nil && m.InteractionPending(session) {
		row.waitIdle = false
	}
	h.mu.Lock()
	delete(h.unsure, key) // held here now: not one to drop
	rows := h.rows[op.MachineID]
	i, found := slices.BinarySearchFunc(rows, op.Seq, func(r *heldRow, seq int64) int { return cmp.Compare(r.Seq, seq) })
	if !found {
		h.rows[op.MachineID] = slices.Insert(rows, i, row)
	}
	n = len(h.rows[op.MachineID])
	revoked := h.revoked[op.CredentialID]
	h.mu.Unlock()
	if revoked {
		h.failRevoked(ctx)
	}
	answer := h.Message(op.MachineID, op.SessionID, op.OpID, lang, computer)
	if fresh {
		h.logf("[%s] %s: a message held (%d held there)", machine, session, n)
		h.changed(machine)
		h.wake(machine) // it may be back already
	}
	return &answer, nil
}

func (h *Book) rowLocked(machine string, seq int64) *heldRow {
	for _, r := range h.rows[machine] {
		if r.Seq == seq {
			return r
		}
	}
	return nil
}

func (h *Book) dropLocked(machine string, seq int64) {
	h.rows[machine] = slices.DeleteFunc(h.rows[machine], func(r *heldRow) bool { return r.Seq == seq })
	if len(h.rows[machine]) == 0 {
		delete(h.rows, machine)
	}
}
