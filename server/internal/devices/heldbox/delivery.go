package heldbox

import (
	"context"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// Queued transfers the input to the node. A2A still needs a transcript echo.
const Queued Outcome = SignedOut + 1

// heldSend advances a session queue in order while its node is ready. It checks for a possible delivery
// before advancing past it.
func (h *Book) heldSend(ctx context.Context, machine, session string) {
	st := h.store
	key := machine + "/" + session
	var checkedUnseen int64
	for {
		attemptCtx, release := ctx, func() {}
		if h.admitAttempt != nil {
			var err error
			attemptCtx, release, err = h.admitAttempt(ctx, machine, session)
			if err != nil {
				h.mu.Lock()
				delete(h.sending, key)
				h.mu.Unlock()
				return
			}
			if release == nil {
				release = func() {}
			}
		}
		m := h.machine(machine)
		var listed time.Time
		ready := false
		if m != nil {
			listed, ready = m.Availability(session)
		}
		blocked := m != nil && m.InteractionPending(session)
		working := m != nil && m.SessionWorking(session)
		now := h.clock.Now()
		h.mu.Lock()
		r, head := h.headLocked(machine, session)
		act := heldDoNothing
		if ctx.Err() == nil && r != nil && !(r.Interaction && blocked) && !(r.waitIdle && working) {
			act = heldActOn(r, head, listed, ready, now)
			if act == heldDoCheck && r.checkFirst() && r.Seq == checkedUnseen {
				act = heldDoSend
			}
		}
		if act == heldDoNothing {
			delete(h.sending, key) // decided with the rows locked: what comes after this goes with the next wake
			h.mu.Unlock()
			release()
			if m != nil && head != heldHeadNone && ctx.Err() == nil {
				if l, ok := m.Availability(session); ok != ready || !l.Equal(listed) ||
					blocked && !m.InteractionPending(session) ||
					working && !m.SessionWorking(session) {
					h.wake(machine) // its node changed meanwhile: its wake found this delivery still running
				}
			}
			return
		}
		seq, id, lang := r.Seq, r.OpID, r.Lang
		if act == heldDoCheck {
			retried := r.checkFirst()
			r.checking = true // a Retry meanwhile answers 409; a Delete may go
			if !retried {
				r.checked = listed // a failed one: read once on this connection, whatever comes of it
			}
			h.mu.Unlock()
			release()
			read, resend := h.heldCheck(ctx, m, machine, session, seq, id, retried)
			if !read { // the next wake reads again
				h.mu.Lock()
				delete(h.sending, key)
				h.mu.Unlock()
				return
			}
			if resend {
				checkedUnseen = seq
			}
			continue // look at the current head again, which the owner could have deleted during the check
		}
		checkedUnseen = 0
		r.State = stateSending // from now on Delete answers that it is being sent
		h.mu.Unlock()
		sctx, cancel := storeContext(ctx)
		claim, claimed, err := st.Claim(sctx, seq, now)
		cancel()
		if err != nil || !claimed {
			// Not marked as being sent: it must not go. A store that has it otherwise is followed (heldSync): being
			// sent there (another manager, or this one's claim whose answer was lost) it may arrive.
			h.mu.Lock()
			if r := h.rowLocked(machine, seq); r != nil {
				r.State = stateWaiting
				if err != nil {
					r.TriedAt = now // the claim may have been taken: its try began now at the latest
				}
			}
			delete(h.sending, key)
			h.mu.Unlock()
			release()
			h.logf("[%s] %s: a held message not sent: the store did not mark it as being sent (%v)", machine, session, err)
			if err == nil {
				h.heldSync(ctx, machine, seq)
			}
			h.changed(machine)
			return
		}
		h.mu.Lock()
		if r := h.rowLocked(machine, seq); r != nil {
			r.TriedAt, r.Attempts = claim.TriedAt, claim.Attempts // the store's: this try's name for its writes
		}
		h.mu.Unlock()
		h.changed(machine)
		checkUnseen := claim.Failure == failureUnclear
		var rev uint64
		if m != nil {
			rev = m.SessionsRevision()
		}
		outcome, reason := h.deliver(attemptCtx, claim.Call, lang, checkUnseen)
		if outcome == Queued && !strings.HasPrefix(id, proto.A2ADeliveryPrefix) {
			outcome = Delivered
		}
		settled := h.heldSettle(ctx, machine, session, seq, outcome, reason, checkUnseen)
		release()
		if !settled {
			h.mu.Lock()
			delete(h.sending, key)
			h.mu.Unlock()
			if outcome == Busy && m != nil && ctx.Err() == nil && m.SessionsRevision() != rev && !m.SessionWorking(session) {
				h.wake(machine)
			}
			return
		}
	}
}

// heldCheck drops a message seen by the node. An explicit retry may send again only after a known-unseen answer.
// Unknown leaves an explicit retry unconfirmed. A failed read is retried up to CheckTries times.
func (h *Book) heldCheck(ctx context.Context, m Machine, machine, session string, seq int64, id string, retried bool) (read, resend bool) {
	defer func() {
		h.mu.Lock()
		if r := h.rowLocked(machine, seq); r != nil {
			r.checking = false
		}
		h.mu.Unlock()
		h.changed(machine)
	}()
	cctx, cancel := context.WithTimeout(ctx, checkWait)
	state, err := m.Echo(cctx, session, id)
	cancel()
	if err != nil {
		h.logf("[%s] %s: a held message that may have arrived: its transcript could not be read: %v", machine, session, err)
		h.mu.Lock()
		r := h.rowLocked(machine, seq)
		tries := 0
		if r != nil {
			r.failedReads++
			tries = r.failedReads
		}
		h.mu.Unlock()
		if tries >= CheckTries {
			h.heldUnconfirmed(ctx, machine, session, seq, retried)
		}
		return false, false
	}
	h.mu.Lock()
	if r := h.rowLocked(machine, seq); r != nil {
		r.failedReads = 0 // read: only failures in a row leave it to the owner
	}
	h.mu.Unlock()
	if state == proto.EchoKnownUnseen {
		return true, retried
	}
	if state != proto.EchoSeen {
		if retried {
			h.heldUnconfirmed(ctx, machine, session, seq, true)
		}
		return true, false
	}
	sctx, scancel := storeContext(ctx)
	defer scancel()
	// Failed, or waiting after the owner's Retry: either way it is there, and never sent again.
	ok, err := h.store.ConfirmHeldOperation(sctx, seq)
	if err != nil {
		h.logf("[%s] %s: a held message that arrived stays: %v", machine, session, err)
		return true, false
	}
	if !ok { // the store has it otherwise (gone: deleted meanwhile): followed
		h.heldSync(ctx, machine, seq)
		return true, false
	}
	h.mu.Lock()
	h.dropLocked(machine, seq)
	h.mu.Unlock()
	h.logf("[%s] %s: a held message that may have arrived is in its transcript: taken as sent", machine, session)
	return true, false
}

// heldUnconfirmed leaves message seq, which may have arrived and was not found or not read, to the owner: failed,
// unconfirmed (a Retry then sends it as it is). retried: it waits (checkFirst); else it failed as unclear.
func (h *Book) heldUnconfirmed(ctx context.Context, machine, session string, seq int64, retried bool) {
	from := stateFailed
	if retried {
		from = stateWaiting
	}
	sctx, cancel := storeContext(ctx)
	ok, err := h.store.SettleHeldOperation(sctx, seq, from, stateFailed, failureUnconfirmed, "")
	cancel()
	switch {
	case err != nil:
		h.logf("[%s] %s: a held message not left to the owner yet: %v", machine, session, err)
	case !ok: // the store has it otherwise (gone: deleted meanwhile)
		h.heldSync(ctx, machine, seq)
	default:
		h.mu.Lock()
		if r := h.rowLocked(machine, seq); r != nil {
			r.State, r.Failure, r.Error = stateFailed, failureUnconfirmed, ""
		}
		h.mu.Unlock()
		h.logf("[%s] %s: a held message that may have arrived is left to the owner", machine, session)
	}
}

type heldReceipt struct {
	attempts int
	outcome  Outcome
}

func (r heldReceipt) save(ctx context.Context, st Store, seq int64) (bool, error) {
	if r.outcome == Queued {
		// Retire the exact try with an unconfirmed receipt. Only A2A follows the echo.
		return st.DiscardHeldTry(ctx, seq, r.attempts)
	}
	return st.DeleteHeldTry(ctx, seq, r.attempts)
}

// heldSettle keeps what delivery seq did; false: the session's delivery stops here (nothing written: its computer
// went; or it may have arrived, and the later ones wait behind it).
func (h *Book) heldSettle(ctx context.Context, machine, session string, seq int64, outcome Outcome, reason string, checkUnseen bool) bool {
	st := h.store
	sctx, cancel := storeContext(ctx)
	defer cancel()
	defer h.changed(machine)
	h.mu.Lock()
	attempts := 0 // the try this was (its writes touch only that try: never a newer claim)
	if r := h.rowLocked(machine, seq); r != nil {
		attempts = r.Attempts
	}
	h.mu.Unlock()
	if outcome == Delivered || outcome == Queued {
		receipt := heldReceipt{attempts: attempts, outcome: outcome}
		ok, err := receipt.save(sctx, st, seq)
		if err == nil && !ok { // The store no longer has this attempt.
			h.heldSync(ctx, machine, seq)
			return true
		}
		h.mu.Lock()
		h.dropLocked(machine, seq)
		if err != nil {
			h.gone[seq] = receipt
		}
		h.mu.Unlock()
		if err != nil {
			h.logf("[%s] %s: held message receipt not saved: %v", machine, session, err)
		} else {
			h.logf("[%s] %s: a held message was handed to the node", machine, session)
		}
		return true
	}
	state, failure := stateFailed, ""
	switch outcome {
	case NotSent, Busy:
		state, reason = stateWaiting, ""
		if checkUnseen {
			failure = failureUnclear // the next connection must check the original send again
		}
	case Refused:
		failure = failureRefused
	case EchoUnknown:
		failure, reason = failureUnconfirmed, ""
	case SignedOut:
		failure = failureSignedOut
	default:
		failure, reason = failureUnclear, ""
	}
	ok, err := st.SettleHeldTry(sctx, seq, attempts, state, failure, reason)
	h.mu.Lock()
	if r := h.rowLocked(machine, seq); r != nil {
		r.State, r.Failure, r.Error = state, failure, reason
		r.waitIdle = outcome == Busy || r.OwnerInteraction && outcome == NotSent
		// Not written: the store still has it as being sent. What was decided stands here, written by heldRepair;
		// it holds the later ones back until then.
		r.stale, r.staleOwn = err != nil, err != nil
	}
	h.mu.Unlock()
	if err != nil {
		h.logf("[%s] %s: a held message's outcome not kept yet: %v", machine, session, err)
		return false
	}
	if !ok { // the store has it otherwise: followed
		h.logf("[%s] %s: a held message's outcome not kept: the store has it otherwise", machine, session)
		h.heldSync(ctx, machine, seq)
		return false
	}
	switch {
	case state == stateWaiting:
		h.logf("[%s] %s: a held message waits again", machine, session)
		return false
	case failure == failureRefused:
		h.logf("[%s] %s: a held message was refused: %s", machine, session, reason)
		return true // nothing typed: the next one goes
	case failure == failureSignedOut:
		return true
	}
	h.logf("[%s] %s: a held message may have arrived: left to the owner", machine, session)
	return false
}
