// Package turnpush follows each session's turns between status snapshots for the manager's finished push
// (assistant/fleet_push.go): when a turn started, which of its ends is the latest, whether background work holds it,
// and, after the push's delay, whether that end is worth a push. The caller passes every moment it reads.
package turnpush

import (
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// Tracker follows each session's turns between status snapshots: when the turn started, which end is the latest
// (gen), and whether it is held for background work.
type Tracker struct {
	mu    sync.Mutex
	turns map[string]*turn
	deps  Dependencies
}

type turn struct {
	start      time.Time
	endedAt    time.Time
	gen        int
	background bool // ended once with background work still running; the next end decides
	// sawBackground: background work was seen running during the turn (HoldIfBackground)
	sawBackground bool
}

// Dependencies say what Settle reads of a session: whether it is a child whose end is its parent's to tell (Child), and
// whether its background work, subagents or workflows still run (Background).
type Dependencies struct {
	Child, Background func(proto.Session) bool
}

// New is a tracker that follows no turn yet.
func New(deps Dependencies) *Tracker { return &Tracker{turns: map[string]*turn{}, deps: deps} }

// Working: the session is working (again). A turn that ended moments ago and resumes is the same turn, so its start
// is kept; any pending end is cancelled.
func (t *Tracker) Working(key string, now time.Time) {
	t.mu.Lock()
	defer t.mu.Unlock()
	tr := t.turns[key]
	if tr == nil {
		tr = &turn{start: now}
		t.turns[key] = tr
	}
	tr.gen++
}

// StartOf: when the session's current (or last held) turn started; zero when not tracked.
func (t *Tracker) StartOf(key string) time.Time {
	t.mu.Lock()
	defer t.mu.Unlock()
	if tr := t.turns[key]; tr != nil {
		return tr.start
	}
	return time.Time{}
}

// Ended: working → done / idle; background is whether background work still runs as it stops. Returns the generation
// the delayed check must still see. A turn that stops on background work is held work from here on, not only once the
// delayed check sees it still running: work that reports back within the delay wakes the agent, the check of this end
// is stale by then, and the woken turn's end is the one push (#4187).
func (t *Tracker) Ended(key string, now time.Time, background bool) int {
	t.mu.Lock()
	defer t.mu.Unlock()
	tr := t.turns[key]
	if tr == nil { // the manager came up mid-turn: count from now
		tr = &turn{start: now}
		t.turns[key] = tr
	}
	tr.gen++
	tr.endedAt = now
	if background {
		tr.background = true
	}
	return tr.gen
}

// SawBackground: the session's turn has background work running (as a working session's list shows it).
func (t *Tracker) SawBackground(key string, now time.Time) {
	t.mu.Lock()
	defer t.mu.Unlock()
	tr := t.turns[key]
	if tr == nil { // the manager came up mid-turn: count from now
		tr = &turn{start: now}
		t.turns[key] = tr
	}
	tr.sawBackground = true
}

// HoldIfBackground: the session's turn stopped and a report woke it unseen (stop and wake in one list): held as
// ended would have, when the turn had background work running.
func (t *Tracker) HoldIfBackground(key string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if tr := t.turns[key]; tr != nil && tr.sawBackground {
		tr.background = true
	}
}

// Drop forgets the session's turn that ended as gen, when nothing happened since, and says when it started (ok): a
// turn told elsewhere is over all the same, and left tracked its start would be the next turn's (#4133).
func (t *Tracker) Drop(key string, gen int) (start time.Time, ok bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	tr := t.turns[key]
	if tr == nil || tr.gen != gen {
		return time.Time{}, false
	}
	delete(t.turns, key)
	return tr.start, true
}

// Verdict is what the delayed check decided.
type Verdict int

const (
	Stale Verdict = iota // something happened since; a later check decides
	Drop                 // no push for this turn
	Hold                 // background work still running: wait for the turn its reports start
	Push                 // push, to the devices whose prefs take a turn this long
)

// Settle runs after the delay. sess is the session now, seen whether the user has looked at it since it finished
// (in herdr or in the app). Everything that makes a push pointless is checked here, at the last moment.
func (t *Tracker) Settle(key string, gen int, sess proto.Session, seen, muted, assistantPushed bool, now time.Time, hold time.Duration) (Verdict, time.Duration) {
	t.mu.Lock()
	defer t.mu.Unlock()
	tr := t.turns[key]
	if tr == nil || tr.gen != gen {
		return Stale, 0
	}
	if sess.Status == proto.StatusWorking {
		return Stale, 0
	}
	took := tr.endedAt.Sub(tr.start)
	if t.deps.Child(sess) || sess.Status != proto.StatusDone || seen || muted || assistantPushed {
		delete(t.turns, key)
		return Drop, took
	}
	if t.deps.Background(sess) {
		if now.Sub(tr.start) > hold {
			delete(t.turns, key)
			return Drop, took
		}
		tr.background = true
		return Hold, took
	}
	// A turn started by a background task's report: on its own the user did not ask for anything; as the end of
	// held work it is exactly the "all done" they want.
	if sess.WokeByTask && !tr.background {
		delete(t.turns, key)
		return Drop, took
	}
	delete(t.turns, key)
	return Push, took
}
