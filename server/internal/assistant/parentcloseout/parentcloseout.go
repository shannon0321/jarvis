// Package parentcloseout decides when the owner of a finished set of pieces needs to review the parent.
package parentcloseout

import (
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	// ReraiseAfter is how long a delivered wake waits for an answer before it is raised again; MaxWakes caps the wakes.
	ReraiseAfter = 30 * time.Minute
	MaxWakes     = 3

	// The states a finished parent shows the owner (the view's steps.closeout). Holding: a piece's work went out short
	// of live, so the parent waits on that delivery while its conversation was asked to close or park it.
	StateAwaiting = "awaiting"
	StateHolding  = "holding"
)

// Piece is one to-do whose part_of names the parent.
type Piece struct {
	ID, Title   string
	Reopened    *time.Time
	Done        bool // closed, whatever way
	Cancelled   bool
	StartFailed bool // its Agent did not start
	Held        bool // accepted, its work out short of live (stopped at its pull request, merged but not live, off)
}

// Parent holds the facts that govern a review request.
type Parent struct {
	Open     bool
	Parked   bool
	Reopened time.Time
	Updated  time.Time
}

// Marker records that a wake was delivered for the pieces named by Key.
type Marker struct {
	Key   string
	At    time.Time
	Count int // wakes delivered for Key; 0 on markers written before re-raising
}

// Verdict names the finished set, the state shown to the owner and whether to send a wake.
type Verdict struct {
	Key   string
	State string
	Wake  bool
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
	return finished(pieces) && slices.ContainsFunc(pieces, Piece.Accepted)
}

// A cancelled set needs a decision too, even though it satisfies no prerequisite.
func finished(pieces []Piece) bool {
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
	return len(pieces) > 0
}

// Key identifies the finished set and the latest reopening of the parent or any of its pieces.
func Key(pieces []Piece, reopened time.Time) string {
	ids := make([]string, 0, len(pieces))
	for _, c := range pieces {
		ids = append(ids, c.ID)
		if c.Reopened != nil && c.Reopened.After(reopened) {
			reopened = *c.Reopened
		}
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

// Evaluate requests review as soon as the pieces finish. An unanswered wake can be repeated a bounded
// number of times. After that the stall watch takes over, unless delivery is still on hold.
func Evaluate(now time.Time, p Parent, pieces []Piece, m *Marker) Verdict {
	if !p.Open || !finished(pieces) {
		return Verdict{}
	}
	v := Verdict{Key: Key(pieces, p.Reopened), State: StateAwaiting}
	if Holds(pieces) {
		v.State = StateHolding
	}
	switch {
	case m == nil || !SameSet(m.Key, v.Key):
		v.Wake = true
	case m.attempts() >= MaxWakes || p.Updated.After(m.At):
		if v.State != StateHolding {
			v.State = ""
		}
	case !p.Parked && now.Sub(m.At) >= ReraiseAfter:
		v.Wake, v.Key = true, v.Key+"#"+strconv.Itoa(m.attempts()+1)
	}
	return v
}

// attempts is how many wakes the marker stands for. A marker without a count was written before wakes were counted
// and before they were capped: it counts as used up, so a deploy does not wake old parents again.
func (m Marker) attempts() int {
	if m.Count <= 0 {
		return MaxWakes
	}
	return m.Count
}
