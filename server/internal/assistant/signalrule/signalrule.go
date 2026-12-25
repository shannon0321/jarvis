// Package signalrule holds the pure decisions about supervision signals that the assistant root acts on: which digest
// goes straight into a running conversation, when a report no longer needs telling, when the card-less review clock
// starts, and when a due estimate is extended without waking its supervisor. It takes plain values, keeps no state and
// imports neither the assistant root nor a sibling domain; the kind names are the wire names of the signals.
package signalrule

import (
	"slices"
	"strings"
	"time"
)

// SentUp says whether a supervision signal is what a supervisor Agent sends up to the conversation above it: its
// completion (a review whose report is "completion"), a decision it needs, or cards it escalated. Such a digest goes
// into the conversation's own input queue even while it works; every other digest is routine and waits in the hub's
// relay queue, where it is held for the owner, re-checked and merged.
func SentUp(kind, report string) bool {
	switch kind {
	case "decide", "escalated":
		return true
	case "review":
		return report == "completion"
	}
	return false
}

// MaxAutoExtensions is how many times a due estimate is extended on its own between two estimates a supervisor or the
// owner set.
const MaxAutoExtensions = 2

// Extension is the estimate after an automatic extension, or false when the estimate is not extended: the Agent made
// no recent progress, or done extensions happened already. It grows by half, and by at least ten minutes.
func Extension(expect, done int, progressed bool) (int, bool) {
	if !progressed || done >= MaxAutoExtensions || expect <= 0 {
		return expect, false
	}
	return expect + max(10, expect/2), true
}

// Repeats says whether text only says again what said already told: said holds text, or the two are nearly the same
// length (the shorter at least 80% of the longer) and one holds the other, ignoring spacing. A short told report
// does not repeat a long text that merely contains it.
func Repeats(text, said string) bool {
	a, b := strings.Join(strings.Fields(text), " "), strings.Join(strings.Fields(said), " ")
	if a == "" || b == "" {
		return false
	}
	if strings.Contains(b, a) {
		return true
	}
	return strings.Contains(a, b) && len(b)*5 >= len(a)*4
}

// Rework kinds, as a review records them (ReworkKind).
const (
	reworkExternalInput  = "external_input"
	reworkSubstantiveNew = "substantive_new"
	reworkRepeatedError  = "repeated_error"
)

// ReworkKind derives a rework's kind: the owner's own input this turn is not a stalled round; a criterion recorded met
// since the previous rework (previous zero: there was none) restarts the stalled count; anything else is another round
// of the same.
func ReworkKind(ownerTurn bool, previous time.Time, metAt []time.Time) string {
	switch {
	case ownerTurn:
		return reworkExternalInput
	case !previous.IsZero() && slices.ContainsFunc(metAt, previous.Before):
		return reworkSubstantiveNew
	}
	return reworkRepeatedError
}

// StalledReworkKind reports whether kind counts toward the tight 2-round stalled/low-ROI cap. A rework with no kind
// counts as stalled, as before kinds existed.
func StalledReworkKind(kind string) bool {
	return kind != reworkExternalInput && kind != reworkSubstantiveNew
}

// Scaled is how long a task that should take expect minutes may go without what a floor watches for (no progress,
// nothing written, only waits) before its supervisor hears of it: floor, or one and a half times its estimate.
func Scaled(floor time.Duration, expect int) time.Duration {
	return max(floor, time.Duration(expect)*time.Minute*3/2)
}

// EstimateEvidence is a positive observation from a driver's job inventory.
// Missing or merely running background work supplies neither progress nor failure.
type EstimateEvidence struct {
	ProgressAt time.Time
	FailureAt  time.Time
}

// IdleRecheck delays judgment while a reconnect is still settling.
func IdleRecheck(connected, now time.Time, grace time.Duration) time.Time {
	if connected.IsZero() || connected.After(now) {
		return time.Time{}
	}
	until := connected.Add(grace)
	if until.After(now) {
		return until
	}
	return time.Time{}
}
