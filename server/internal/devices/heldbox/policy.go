package heldbox

import (
	"slices"
	"time"
)

// Outcome describes the transport result the queue must persist.
type Outcome int

const (
	Delivered Outcome = iota
	NotSent
	Busy
	Refused
	Unclear
	EchoUnknown
	SignedOut
)

type heldHead int

const (
	heldHeadNone    heldHead = iota // nothing to do now: none waits, or one ahead is being sent or changed
	heldHeadSend                    // the next one to send
	heldHeadUnclear                 // one that may have arrived holds the rest back
)

// headLocked is what leads the session's held messages: the first that goes next or holds the rest back. One being
// sent, or the owner's (Retry, Delete) or the expiry's to change now, holds the later ones back whatever its state
// (heldHeadNone); one that may have arrived too (heldHeadUnclear); a refused or expired one does not. h.mu is held.
func (h *Book) headLocked(machine, session string) (*heldRow, heldHead) {
	for _, r := range h.rows[machine] {
		if r.SessionID != session {
			continue
		}
		switch {
		case r.taken(), r.stale, r.State == stateSending:
			return r, heldHeadNone
		case r.unclear():
			return r, heldHeadUnclear
		case r.awaitsOwner(): // unconfirmed: looked for already; the owner decides
			return r, heldHeadNone
		case r.State == stateWaiting:
			return r, heldHeadSend
		}
	}
	return nil, heldHeadNone
}

func (h *Book) wake(machine string) { h.Wake(machine, nil) }

// Wake schedules eligible sends for the named sessions. A nil list includes all sessions on the machine.
func (h *Book) Wake(machine string, only []string) {
	h.mu.Lock()
	ctx := h.ctx
	if !h.loaded || ctx == nil || ctx.Err() != nil || len(h.rows[machine]) == 0 {
		h.mu.Unlock()
		return
	}
	type due struct {
		session string
		head    heldHead
		row     heldRow
	}
	var sessions []string
	for _, r := range h.rows[machine] {
		if !slices.Contains(sessions, r.SessionID) && (only == nil || slices.Contains(only, r.SessionID)) {
			sessions = append(sessions, r.SessionID)
		}
	}
	now := h.clock.Now()
	var dues []due
	for _, session := range sessions {
		if h.sending[machine+"/"+session] {
			continue
		}
		if r, head := h.headLocked(machine, session); head != heldHeadNone {
			dues = append(dues, due{session, head, *r})
		}
	}
	h.mu.Unlock()
	if len(dues) == 0 { // only failed ones, or every session's delivery runs: nothing to look up
		return
	}
	m := h.machine(machine)
	if m == nil {
		return
	}
	dues = slices.DeleteFunc(dues, func(e due) bool { // not under h.mu
		listed, ready := m.Availability(e.session)
		return heldActOn(&e.row, e.head, listed, ready, now) == heldDoNothing ||
			e.row.Interaction && m.InteractionPending(e.session) ||
			e.row.waitIdle && m.SessionWorking(e.session)
	})
	var start []string
	h.mu.Lock()
	for _, e := range dues {
		if key := machine + "/" + e.session; !h.sending[key] {
			h.sending[key] = true
			start = append(start, e.session)
		}
	}
	h.mu.Unlock()
	for _, session := range start {
		h.dispatch(func() { h.heldSend(ctx, machine, session) })
	}
}

// heldAction is what a session's held messages need now (heldActOn).
type heldAction int

const (
	heldDoNothing heldAction = iota
	heldDoSend               // send its head
	heldDoCheck              // read the transcript for its head first
)

// heldActOn chooses what to do with the queue head given node availability. Possible deliveries are checked
// once per connection that lists the session. A retried message is checked as soon as its node can take it.
func heldActOn(r *heldRow, head heldHead, listed time.Time, ready bool, now time.Time) heldAction {
	switch {
	case head == heldHeadUnclear:
		if !listed.IsZero() && !listed.Equal(r.checked) {
			return heldDoCheck
		}
	case head != heldHeadSend:
	case r.checkFirst(): // the owner's decision: it does not expire
		if ready {
			return heldDoCheck
		}
	case r.expired(now):
	case ready:
		return heldDoSend
	}
	return heldDoNothing
}

// heldTryOver reports when no live send can still own the try.
func heldTryOver(tried, now time.Time) bool { return now.Sub(tried) > SendTimeout+time.Minute }
