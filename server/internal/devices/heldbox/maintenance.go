package heldbox

import (
	"context"
	"maps"
	"slices"
)

// Expire fails messages that have waited a day for their computer. A message blocked by a possible delivery
// stays queued for the owner. Its waiting period is renewed so it has nearly a day once the owner decides.
func (h *Book) Expire(ctx context.Context) {
	now := h.clock.Now()
	type due struct {
		machine string
		seq     int64
		renew   bool
	}
	var dues []due
	h.mu.Lock()
	for machine, rows := range h.rows {
		behind := map[string]bool{}
		for _, r := range rows {
			switch {
			case r.awaitsOwner(), r.checkFirst():
				// A retried one to be looked for is the owner's decision already: it does not expire (a Delete
				// still works, and the expiry would drop its mark), and the later ones wait behind it.
				behind[r.SessionID] = true
			case r.State != stateWaiting || r.taken() || r.stale:
			case behind[r.SessionID] && now.Sub(r.HeldAt) >= blockedRenew:
				r.busy = true // neither sent nor changed by the owner meanwhile
				dues = append(dues, due{machine, r.Seq, true})
			case !behind[r.SessionID] && r.expired(now):
				r.busy = true
				dues = append(dues, due{machine, r.Seq, false})
			}
		}
	}
	h.mu.Unlock()
	changed, touched := map[string]bool{}, map[string]bool{}
	for _, e := range dues {
		touched[e.machine] = true // its busy mark held the later ones back meanwhile
		sctx, cancel := storeContext(ctx)
		var ok bool
		var err error
		if e.renew {
			ok, err = h.store.RenewHeldOperation(sctx, e.seq, now)
		} else {
			ok, err = h.store.SettleHeldOperation(sctx, e.seq, stateWaiting, stateFailed, failureExpired, "")
		}
		cancel()
		h.mu.Lock()
		if r := h.rowLocked(e.machine, e.seq); r != nil {
			r.busy = false
			switch {
			case err != nil: // the next look tries again
			case ok && e.renew:
				r.HeldAt = now
			case ok:
				r.State, r.Failure, r.Error = stateFailed, failureExpired, ""
				changed[e.machine] = true
			case !e.renew: // the store has it otherwise: left to the owner
				r.State, r.Failure, r.Error = stateFailed, failureUnclear, ""
				changed[e.machine] = true
			}
		}
		h.mu.Unlock()
		switch {
		case err != nil:
			h.logf("[%s] a held message's wait not kept: %v", e.machine, err)
		case ok && !e.renew:
			h.logf("[%s] a held message expired: its computer was away for %s", e.machine, expiry)
		}
	}
	for machine := range changed {
		h.changed(machine)
	}
	for machine := range touched {
		h.wake(machine) // the ones an expired (or busy) message held back go now
	}
}

// heldMirror takes into memory what the store has of r after it did not take the owner's change: gone, it is
// dropped (held false); waiting or failed, so it is here too. Being sent: stale when no delivery of its session runs
// here and the try is over (this manager's own that it could not write, or one begun longer ago than any try takes),
// so the owner's change may be written over it; else ErrSendingNow (another manager on the same database, in a
// switch-over, may be sending it), left as it is here.
func (h *Book) heldMirror(ctx context.Context, r *heldRow) (held, stale bool, attempts int, err error) {
	sctx, cancel := storeContext(ctx)
	defer cancel()
	op, found, err := h.store.Lookup(sctx, r.MachineID, r.SessionID, r.OpID)
	if err != nil {
		return true, false, 0, err
	}

	h.mu.Lock()
	defer h.mu.Unlock()
	row := h.rowLocked(r.MachineID, r.Seq)
	switch {
	case !found:
		h.dropLocked(r.MachineID, r.Seq)
		return false, false, 0, nil
	case op.State == stateSending:
		own := row != nil && row.stale && row.staleOwn && row.Attempts == op.Attempts
		if !h.sending[r.MachineID+"/"+r.SessionID] && (own || heldTryOver(op.TriedAt, h.clock.Now())) {
			return true, true, op.Attempts, nil
		}
		return true, false, 0, ErrSendingNow
	}
	if row != nil {
		row.State, row.Failure, row.Error, row.HeldAt, row.stale = op.State, op.Failure, op.Error, op.HeldAt, false
	}
	return true, false, 0, nil
}

// heldSync takes into memory what the store has of message seq of machine after it did not take a delivery's write:
// gone, it is dropped; being sent (another manager, or this one's claim whose answer was lost), it may arrive: unclear
// here, stale until Repair writes that once the try is over; else as the store has it.
func (h *Book) heldSync(ctx context.Context, machine string, seq int64) {
	h.mu.Lock()
	r := h.rowLocked(machine, seq)
	var key heldRow
	if r != nil {
		key = *r
	}
	h.mu.Unlock()
	if r == nil {
		return
	}
	sctx, cancel := storeContext(ctx)
	op, found, err := h.store.Lookup(sctx, key.MachineID, key.SessionID, key.OpID)
	cancel()
	h.mu.Lock()
	defer h.mu.Unlock()
	r = h.rowLocked(machine, seq)
	switch {
	case r == nil:
	case err != nil: // not read: it may have arrived
		r.State, r.Failure, r.Error = stateFailed, failureUnclear, ""
	case !found:
		h.dropLocked(machine, seq)
	case op.State == stateSending:
		// The try it holds is the one judged, by its attempts: a repair never writes over a newer one.
		r.State, r.Failure, r.Error, r.stale, r.staleOwn = stateFailed, failureUnclear, "", true, false
		r.Attempts = op.Attempts
		if !op.TriedAt.IsZero() {
			r.TriedAt = op.TriedAt
		}
	default:
		r.State, r.Failure, r.Error, r.HeldAt, r.stale = op.State, op.Failure, op.Error, op.HeldAt, false
	}
}

// Repair reconciles unsettled sends, failed deletes and holds whose acknowledgement was lost.
// Writes touch only the attempt that was judged and wait until that attempt has finished. Rows undergoing an
// owner action stay reserved.
func (h *Book) Repair(ctx context.Context) {
	now := h.clock.Now()
	var dues []heldRow
	gone := map[int64]int{}
	h.mu.Lock()
	for machine, rows := range h.rows {
		for _, r := range rows {
			if r.stale && !r.taken() && !h.sending[machine+"/"+r.SessionID] && (r.staleOwn || heldTryOver(r.TriedAt, now)) {
				r.busy = true
				dues = append(dues, *r)
			}
		}
	}
	maps.Copy(gone, h.gone)
	type unsureKey struct {
		key  heldKey
		done chan struct{}
	}
	var unsure []unsureKey
	for k := range h.unsure {
		switch {
		case slices.ContainsFunc(h.rows[k.machine], func(r *heldRow) bool { return r.SessionID == k.session && r.OpID == k.id }):
			delete(h.unsure, k) // held here since
		case h.holding[k] > 0: // a hold of it runs (the app sent it again): looked at next time
		default:
			done := make(chan struct{}) // a hold of it meanwhile waits until this delete is over
			h.repairing[k] = done
			unsure = append(unsure, unsureKey{k, done})
		}
	}
	h.mu.Unlock()
	st := h.store
	for _, u := range unsure {
		sctx, cancel := storeContext(ctx)
		ok, err := st.DeleteUnsure(sctx, u.key.machine, u.key.session, u.key.id)
		cancel()
		h.mu.Lock()
		delete(h.repairing, u.key)
		close(u.done)
		if err == nil { // dropped, or not there (never kept, or held since and tried)
			delete(h.unsure, u.key)
		}
		h.mu.Unlock()
		if err == nil && ok {
			h.logf("[%s] %s: a message the app was told failed, kept all the same, dropped", u.key.machine, u.key.session)
		}
	}
	for seq, attempts := range gone {
		sctx, cancel := storeContext(ctx)
		_, err := st.DeleteHeldTry(sctx, seq, attempts)
		cancel()
		if err == nil { // deleted, or that try is not there any more
			h.mu.Lock()
			delete(h.gone, seq)
			h.mu.Unlock()
		}
	}
	touched := map[string]bool{}
	for _, r := range dues {
		touched[r.MachineID] = true
		sctx, cancel := storeContext(ctx)
		ok, err := st.SettleHeldTry(sctx, r.Seq, r.Attempts, r.State, r.Failure, r.Error)
		cancel()
		h.mu.Lock()
		if row := h.rowLocked(r.MachineID, r.Seq); row != nil {
			row.busy = false
			if err == nil && ok {
				row.stale, row.staleOwn = false, false
			}
		}
		h.mu.Unlock()
		switch {
		case err != nil: // the next look tries again
			h.logf("[%s] %s: a held message's outcome not kept yet: %v", r.MachineID, r.SessionID, err)
		case ok:
			h.logf("[%s] %s: a held message's outcome kept at last", r.MachineID, r.SessionID)
		default: // the store has it otherwise (a newer try, or another change)
			h.heldSync(ctx, r.MachineID, r.Seq)
		}
	}
	for machine := range touched {
		h.changed(machine)
		h.wake(machine) // what it held back, its busy mark too, goes now
	}
}

// Revoked reports whether this manager has observed credential revocation.
func (h *Book) Revoked(id string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.revoked[id]
}

// Revoke records the event before doing store work so a concurrent delivery can see it.
func (h *Book) Revoke(id string) {
	h.mu.Lock()
	if h.revoked == nil {
		h.revoked = make(map[string]bool)
	}
	h.revoked[id] = true
	h.mu.Unlock()
	ctx := context.Background()
	if h.Load(ctx) {
		h.failRevoked(ctx)
	}
}

// failRevoked fails the rows that are safe to change now. The tick retries rows busy with a delivery,
// a user action or a store failure. A claimed delivery checks the hub itself before sending.
func (h *Book) failRevoked(ctx context.Context) {
	h.mu.Lock()
	if len(h.revoked) == 0 {
		h.mu.Unlock()
		return
	}
	var rows []Operation
	for _, machineRows := range h.rows {
		for _, r := range machineRows {
			if h.revoked[r.CredentialID] && !r.busy && !r.stale && r.State != stateSending && r.Failure != failureSignedOut {
				r.busy = true
				rows = append(rows, r.Operation)
			}
		}
	}
	h.mu.Unlock()
	if len(rows) == 0 {
		return
	}

	sctx, cancel := storeContext(ctx)
	defer cancel()
	st := h.store
	changed := make(map[string]bool)
	for _, row := range rows {
		ok, err := st.SettleHeldOperation(sctx, row.Seq, row.State, stateFailed, failureSignedOut, "")
		if err != nil {
			h.logf("fail held message from a signed-out device: %v", err)
		} else if !ok {
			h.heldSync(ctx, row.MachineID, row.Seq)
		}
		h.mu.Lock()
		if r := h.rowLocked(row.MachineID, row.Seq); r != nil {
			r.busy = false
			if ok {
				r.State, r.Failure, r.Error = stateFailed, failureSignedOut, ""
			}
		}
		h.mu.Unlock()
		if err == nil {
			changed[row.MachineID] = true
		}
	}
	for machine := range changed {
		h.changed(machine)
		h.wake(machine)
	}
}
