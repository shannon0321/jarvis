// Package parentcloseout holds the rules for closing the to-do that stands for a request in pieces: which parent is a
// plain container of dispatched pieces, when its pieces count as finished, how long the set must stay still, when a
// wake that nobody answered is raised again, and the roll-up the hub writes when it closes a container itself. It reads
// plain values only; the assistant root turns its to-dos into them and acts on the verdict.
package parentcloseout

import (
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/i18n"
)

const (
	// SettleWindow is how long the parent's set of pieces, and their states, must have stayed unchanged before anything
	// is closed or raised: pieces are attached one call at a time.
	SettleWindow = 90 * time.Second
	// ReraiseAfter is how long a delivered wake waits for an answer before it is raised again; MaxWakes caps the wakes.
	ReraiseAfter = 30 * time.Minute
	MaxWakes     = 3

	// The states a finished parent shows the owner (the view's steps.closeout). Holding: a piece's work went out short
	// of live, so the parent waits on that delivery while its conversation was asked to close or park it.
	StateClosing  = "closing"
	StateAwaiting = "awaiting"
	StateHolding  = "holding"
)

// Piece is one to-do whose part_of names the parent.
type Piece struct {
	ID, Title    string
	Done         bool // closed, whatever way
	Cancelled    bool
	CancelReason string
	StartFailed  bool // its Agent did not start
	Dispatched   bool // has an origin conversation or a supervision ledger
	Held         bool // accepted, its work out short of live (stopped at its pull request, merged but not live, off)
	Changed      time.Time
	Criteria     int // acceptance criteria it had, and how many were met
	Met          int
	PRs          []string // delivery or merged PR links
}

// Parent is the to-do the pieces belong to.
type Parent struct {
	Open bool // not done, not cancelled, no start error
	// NeverWake: an ask or an outside decision, which nobody is asked to close; NeverAutoClose: a concern, which only
	// its report to the owner closes, so its conversation is woken to report instead.
	NeverWake      bool
	NeverAutoClose bool
	HasAgent       bool // an Agent works on it now
	OwnAgent       bool // an Agent was ever linked to it
	HasLedger      bool // acceptance criteria of its own (a supervision ledger)
	Parked         bool
	HoldUntil      time.Time // a reminder or due moment still ahead holds the parent open
	Reopened       time.Time
	Updated        time.Time // its latest write, a note or a park included
}

// Marker records that a wake was delivered for the pieces named by Key.
type Marker struct {
	Key   string
	At    time.Time
	Count int // wakes delivered for Key; 0 on markers written before re-raising
}

// Action is what the hub does with a parent now.
type Action int

const (
	ActionNone  Action = iota
	ActionWait         // finished, but the settle window is not over
	ActionClose        // a container: close it with the roll-up
	ActionWake         // raise the closeout wake
)

// Verdict is the outcome of Evaluate. Key is the wake's key, with a "#n" attempt suffix after the first.
type Verdict struct {
	Action    Action
	State     string
	Container bool
	Key       string
}

// IsContainer: a parent with no criteria of its own, no Agent of its own, that is no concern, ask or outside decision,
// and whose pieces are all dispatched tasks, none of them out short of live. It is read off the data, so parents made
// before it existed qualify. A held piece leaves the parent to its conversation: the request is not delivered yet.
func IsContainer(p Parent, pieces []Piece) bool {
	return !p.HasLedger && !p.HasAgent && !p.OwnAgent && !p.NeverWake && !p.NeverAutoClose && len(pieces) > 0 &&
		!slices.ContainsFunc(pieces, func(c Piece) bool { return !c.Dispatched || c.Held })
}

// Holds: one of the pieces is out short of live.
func Holds(pieces []Piece) bool {
	return slices.ContainsFunc(pieces, func(c Piece) bool { return c.Held })
}

// Accepted: the piece is done and was neither cancelled nor failed to start.
func (c Piece) Accepted() bool { return c.Done && !c.Cancelled && !c.StartFailed }

// Ready: no piece is open, at least one was accepted, and no failed start is left without a replacement (an accepted
// piece with the same title).
func Ready(pieces []Piece) bool {
	accepted := map[string]bool{}
	for _, c := range pieces {
		if c.Accepted() {
			accepted[strings.ToLower(strings.TrimSpace(c.Title))] = true
		}
	}
	for _, c := range pieces {
		switch {
		case c.Cancelled || c.Accepted():
		case c.StartFailed && accepted[strings.ToLower(strings.TrimSpace(c.Title))]:
		default:
			return false
		}
	}
	return len(accepted) > 0
}

// Key identifies the finished set of pieces (and the parent's reopen generation) a wake was raised for.
func Key(pieces []Piece, reopened time.Time) string {
	ids := make([]string, 0, len(pieces))
	for _, c := range pieces {
		ids = append(ids, c.ID)
	}
	sort.Strings(ids)
	key := "children:" + strings.Join(ids, ",")
	if !reopened.IsZero() {
		key += "@reopen:" + reopened.UTC().Truncate(time.Microsecond).Format(time.RFC3339Nano)
	}
	return key
}

// SameSet says whether wake key a belongs to the finished set that key b names, whatever attempt each is.
func SameSet(a, b string) bool {
	a, _, _ = strings.Cut(a, "#")
	b, _, _ = strings.Cut(b, "#")
	return a == b
}

// Evaluate decides what to do at now with parent p whose pieces are given; m is the wake marker kept for it, if any.
func Evaluate(now time.Time, p Parent, pieces []Piece, m *Marker) Verdict {
	if !p.Open || p.NeverWake || p.HasAgent || !Ready(pieces) {
		return Verdict{}
	}
	var last time.Time
	for _, c := range pieces {
		if c.Changed.After(last) {
			last = c.Changed
		}
	}
	held := Holds(pieces)
	v := Verdict{Key: Key(pieces, p.Reopened), Container: IsContainer(p, pieces), State: StateAwaiting}
	if held {
		v.State = StateHolding
	}
	settled := now.Sub(last) >= SettleWindow
	if v.Container {
		if p.HoldUntil.After(now) || p.Reopened.After(last) { // held by a date, or reopened by the owner after the pieces ended
			return Verdict{Container: true}
		}
		v.State = StateClosing
	}
	switch {
	case !settled:
		v.Action = ActionWait
	case v.Container:
		v.Action = ActionClose
	case m == nil || !SameSet(m.Key, v.Key):
		v.Action = ActionWake
	case m.attempts() < MaxWakes && now.Sub(m.At) >= ReraiseAfter && !p.Parked && !p.Updated.After(m.At):
		v.Action, v.Key = ActionWake, v.Key+"#"+strconv.Itoa(m.attempts()+1)
	}
	// A parent is awaiting only while a wake is pending or may still be raised again. Once the wakes are used up (or a
	// note recorded since the last one ended them) nobody will be told again: it counts as unattended. A holding one
	// still waits on its delivery outside, whoever was told.
	if v.Action == ActionNone && !v.Container && !held && (m == nil || m.attempts() >= MaxWakes || p.Updated.After(m.At)) {
		v.State = ""
	}
	return v
}

// Unchanged says whether the pieces now are the pieces a close was decided on, and still all finished: none reopened,
// attached, replaced or changed in between.
func Unchanged(decided, now []Piece) bool {
	return Ready(now) && slices.EqualFunc(now, decided, func(a, b Piece) bool {
		return a.ID == b.ID && a.Done == b.Done && a.Cancelled == b.Cancelled && a.StartFailed == b.StartFailed && a.Changed.Equal(b.Changed)
	})
}

// attempts is how many wakes the marker stands for. A marker without a count was written before wakes were counted
// and before they were capped: it counts as used up, so a deploy does not wake old parents again.
func (m Marker) attempts() int {
	if m.Count <= 0 {
		return MaxWakes
	}
	return m.Count
}

// RollUp is the result text of a closed container: each piece's verdict (with the cancel reason, the criteria met and
// the delivery links) in the owner's language, one line each under a heading.
func RollUp(l i18n.Lang, pieces []Piece) string {
	accepted := 0
	for _, c := range pieces {
		if c.Accepted() {
			accepted++
		}
	}
	lines := []string{i18n.T(l, "assistant-todos.closeout_head", i18n.Args{"accepted": accepted, "cancelled": len(pieces) - accepted})}
	for _, c := range pieces {
		a := i18n.Args{"title": c.Title}
		switch {
		case c.Accepted():
			line := i18n.T(l, "assistant-todos.closeout_accepted", a)
			if c.Criteria > 0 {
				a["met"], a["total"] = c.Met, c.Criteria
				line = i18n.T(l, "assistant-todos.closeout_accepted_criteria", a)
			}
			if len(c.PRs) > 0 {
				line += i18n.T(l, "assistant-todos.closeout_prs", i18n.Args{"links": strings.Join(c.PRs, ", ")})
			}
			lines = append(lines, line)
		case c.Cancelled && strings.TrimSpace(c.CancelReason) != "":
			a["reason"] = strings.Join(strings.Fields(c.CancelReason), " ")
			lines = append(lines, i18n.T(l, "assistant-todos.closeout_cancelled_reason", a))
		case c.Cancelled:
			lines = append(lines, i18n.T(l, "assistant-todos.closeout_cancelled", a))
		}
	}
	return strings.Join(lines, "\n")
}
