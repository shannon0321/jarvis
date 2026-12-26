package heldbox

import (
	"context"
	"errors"
	"time"
)

// heldFind finds held message msg of session sid of machine ("": any machine) and marks it busy for the owner's
// change; nil when there is none. err: it is being sent now (or, but for a Delete, its transcript is being read).
func (h *Book) heldFind(machine, sid, msg string, deleting bool) (*heldRow, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for m, rows := range h.rows {
		if machine != "" && m != machine {
			continue
		}
		for _, r := range rows {
			if r.SessionID != sid || r.OpID != msg {
				continue
			}
			if r.State == stateSending || r.busy || r.checking && !deleting {
				return nil, ErrSendingNow
			}
			r.busy = true
			c := *r
			return &c, nil
		}
	}
	return nil, nil
}

// Retry is the owner's Retry: a message that failed waits again, a new day from now, and goes at once when its
// computer is there (one that may have arrived too: the owner checked). found false: no such held message.
func (h *Book) Retry(ctx context.Context, machine, sid, msg string) (bool, error) {
	if !h.Load(ctx) {
		return false, nil
	}

	r, err := h.heldFind(machine, sid, msg, false)
	if r == nil {
		return err != nil, err
	}
	h.mu.Lock()
	signedOut := r.Failure == failureSignedOut || h.revoked[r.CredentialID]
	if row := h.rowLocked(r.MachineID, r.Seq); signedOut && row != nil {
		row.busy = false
	}
	h.mu.Unlock()
	if signedOut {
		return true, ErrSignedOut
	}
	now := h.clock.Now()
	held, wrote, check := true, false, false
	if r.State != stateWaiting { // a waiting one is only woken: nothing to write
		held, wrote, check, err = h.heldRetryStore(ctx, r, now)
	}
	h.mu.Lock()
	if row := h.rowLocked(r.MachineID, r.Seq); row != nil {
		row.busy = false
		row.waitIdle = false
		row.checked, row.failedReads = time.Time{}, 0 // one that may have arrived is looked for again
		if wrote {
			row.State, row.Failure, row.Error, row.HeldAt, row.stale = stateWaiting, "", "", now, false
			if check {
				row.Failure = failureUnclear
			}
		}
	}
	h.mu.Unlock()
	h.changed(r.MachineID)
	h.wake(r.MachineID) // its busy mark held the later ones back; retried, it goes now
	switch {
	case err != nil:
		if !errors.Is(err, ErrSendingNow) {
			h.logf("[%s] %s: a held message's retry not kept: %v", r.MachineID, sid, err)
			err = ErrStore
		}
		return true, err
	case !held:
		return false, nil
	}
	h.logf("[%s] %s: a held message retried by the owner", r.MachineID, sid)
	return true, nil
}

// heldRetryStore writes the owner's Retry of failed r. held false: the store no longer has it; wrote: it waits again
// there, check: to be looked for in the transcript before it goes (it may have arrived). A store that has it otherwise
// is followed (heldMirror); one it has as being sent by a try that is over gets that try written as unclear first,
// then the Retry, never over a newer try; else ErrSendingNow.
func (h *Book) heldRetryStore(ctx context.Context, r *heldRow, now time.Time) (held, wrote, check bool, err error) {
	st := h.store
	sctx, cancel := storeContext(ctx)
	defer cancel()
	ok, check, err := st.RetryHeldOperation(sctx, r.Seq, now)
	if err != nil || ok {
		return true, ok, check, err
	}
	held, stale, attempts, err := h.heldMirror(ctx, r) // only a failed one is retried
	if err != nil || !stale {
		return held, false, false, err
	}
	// That try is over: what it was decided here when it was this manager's own (nothing typed: refused, expired, or
	// waiting), else it may have arrived (unclear: looked for before it goes).
	failure := failureUnclear
	if r.stale && r.staleOwn && r.Attempts == attempts && r.Failure != failureUnclear {
		failure = r.Failure
	}
	settled, err := st.SettleHeldTry(sctx, r.Seq, attempts, stateFailed, failure, "")
	if err == nil && settled {
		if ok, check, err = st.RetryHeldOperation(sctx, r.Seq, now); err == nil && ok {
			return true, true, check, nil
		}
	}
	if err != nil {
		return true, false, false, err
	}
	// The store changed meanwhile (a newer try, or another change): answered from what it has now.
	if held, _, _, err = h.heldMirror(ctx, r); err == nil && held {
		err = ErrSendingNow
	}
	return held, false, false, err
}

// Delete is the owner's Delete on a message that waits or failed; ErrSendingNow while it is being sent.
func (h *Book) Delete(ctx context.Context, machine, sid, msg string) (bool, error) {
	if !h.Load(ctx) {
		return false, nil
	}

	r, err := h.heldFind(machine, sid, msg, true)
	if r == nil {
		return err != nil, err
	}
	sctx, cancel := storeContext(ctx)
	defer cancel()
	gone, err := h.heldDeleteStore(ctx, sctx, r)
	h.mu.Lock()
	if err == nil && !gone {
		err = ErrSendingNow
	}
	if err != nil {
		if row := h.rowLocked(r.MachineID, r.Seq); row != nil {
			row.busy = false
		}
		h.mu.Unlock()
		if !errors.Is(err, ErrSendingNow) {
			h.logf("[%s] %s: a held message's delete not kept: %v", r.MachineID, sid, err)
			err = ErrStore
		}
		h.changed(r.MachineID) // the store's row may have been taken in meanwhile (heldMirror)
		h.wake(r.MachineID)    // its busy mark held the later ones back
		return true, err
	}
	h.dropLocked(r.MachineID, r.Seq)
	h.mu.Unlock()
	h.logf("[%s] %s: a held message deleted by the owner", r.MachineID, sid)
	h.changed(r.MachineID)
	h.wake(r.MachineID) // the ones it held back go now
	return true, nil
}

// heldDeleteStore writes the owner's Delete of r: gone, the store no longer has it. A store that has it otherwise is
// followed (heldMirror); one it has as being sent by a try that is over gets that try deleted, never a newer one; a
// delete that did not apply is answered from what the store has then, never counted as done.
func (h *Book) heldDeleteStore(ctx, sctx context.Context, r *heldRow) (gone bool, err error) {
	st := h.store
	ok, err := st.DeleteHeldOperation(sctx, r.Seq) // never one being sent
	if err != nil || ok {
		return ok, err
	}
	held, stale, attempts, err := h.heldMirror(ctx, r)
	switch {
	case err != nil:
		return false, err
	case !held:
		return true, nil // gone already
	case !stale:
		return false, ErrSendingNow // the store has it, and not waiting or failed: being sent
	}
	if ok, err = st.DiscardHeldTry(sctx, r.Seq, attempts); err != nil || ok {
		return ok, err
	}
	// The store changed meanwhile (a newer try): answered from what it has now.
	if held, _, _, err = h.heldMirror(ctx, r); err != nil {
		return false, err
	}
	return !held, nil
}

// CancelPending withdraws selected automated sends still waiting on an interaction.
// Match is a pure ID predicate. Withdraw conditionally deletes a waiting row from the store.
func (h *Book) CancelPending(ctx context.Context, machine, session string,
	match func(id string) bool, withdraw func(context.Context, int64) (bool, error)) (int, error) {
	if !h.Load(ctx) {
		return 0, ErrStore
	}
	h.mu.Lock()
	var pending []*heldRow
	for _, r := range h.rows[machine] {
		if r.SessionID != session || !r.Interaction || r.OwnerInteraction || !match(r.OpID) || r.State != stateWaiting || r.checkFirst() {
			continue
		}
		if r.taken() || r.stale {
			h.mu.Unlock()
			return 0, ErrSendingNow
		}
		pending = append(pending, r)
	}
	for _, r := range pending {
		r.busy = true
	}
	h.mu.Unlock()
	if len(pending) == 0 {
		return 0, nil
	}
	defer func() {
		h.mu.Lock()
		for _, r := range pending {
			r.busy = false
		}
		h.mu.Unlock()
		h.changed(machine)
		h.wake(machine)
	}()

	sctx, cancel := storeContext(ctx)
	defer cancel()
	for i, r := range pending {
		ok, err := withdraw(sctx, r.Seq)
		if err != nil {
			return i, ErrStore
		}
		if !ok {
			return i, ErrSendingNow
		}
		h.mu.Lock()
		h.dropLocked(machine, r.Seq)
		h.mu.Unlock()
	}
	return len(pending), nil
}
