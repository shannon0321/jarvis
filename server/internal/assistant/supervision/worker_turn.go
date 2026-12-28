package supervision

import (
	"fmt"
	"strings"
	"time"
)

const (
	earlyReportPrefix = "early:"
	stretchSep        = "#stretch@"
)

// ReportSettles is how long a worker's report and the end of its turn are one piece of news: a done report waits that
// long to be told with the end, and an end within it adds nothing to a question. A worker that goes on for longer did more.
const ReportSettles = time.Minute

// CheckKey formats a NextCheckAt deadline to the microsecond precision stored in SQLite.
func CheckKey(at time.Time) string {
	return at.UTC().Truncate(time.Microsecond).Format(time.RFC3339Nano)
}

// CheckKeyEpoch appends a non-zero control epoch to CheckKey.
func CheckKeyEpoch(at time.Time, epoch uint64) string {
	key := CheckKey(at)
	if epoch != 0 {
		return fmt.Sprintf("%s/%d", key, epoch)
	}
	return key
}

// Schedule invokes fn after delay using after when injected by a test, else time.AfterFunc.
func Schedule(after func(time.Duration, func()), delay time.Duration, fn func()) {
	if after != nil {
		after(delay, fn)
		return
	}
	time.AfterFunc(delay, fn)
}

// WorkerTurnKey identifies one worker stretch without changing a runtime's native TurnID contract.
// When a runtime keeps an open native TurnID across reactive subagent wakes, the observed stretch
// timestamp distinguishes each wake cycle while staying stable between a done report and turn settlement.
func WorkerTurnKey(turnID string, open bool, stretch, created time.Time, worked bool) string {
	if !worked {
		stretch = created
	}
	if turnID == "" {
		return stretch.UTC().Format(time.RFC3339Nano)
	}
	if open && worked && !stretch.IsZero() {
		return turnID + stretchSep + stretch.UTC().Format(time.RFC3339Nano)
	}
	return turnID
}

// EarlyReportKey derives a distinct signal key for an early done-report wake so delivering it
// cannot deduplicate the worker's later settled stop for the same turn.
func EarlyReportKey(turnKey string, at time.Time) string {
	return earlyReportPrefix + turnKey + "|" + at.UTC().Format(time.RFC3339Nano)
}

// DoneReportWake selects the follow-up wake key when a done-report timer fires.
// Returns ("", false, false) when the worker moved to another turn or still has running children while settled.
func DoneReportWake(curKey, reportKey string, reportAt time.Time, settled, childrenRunning bool) (key string, early, ok bool) {
	if curKey != reportKey && !SameWorkerTurn(curKey, reportKey) {
		return "", false, false
	}
	if !settled {
		return EarlyReportKey(reportKey, reportAt), true, true
	}
	if childrenRunning {
		return "", false, false
	}
	return curKey, false, true
}

func unwrapWorkerTurnKey(key string) (turnID string, stretch time.Time, hasStretch bool) {
	if rest, ok := strings.CutPrefix(key, earlyReportPrefix); ok {
		if base, _, found := strings.Cut(rest, "|"); found {
			key = base
		} else {
			key = rest
		}
	}
	if id, raw, ok := strings.Cut(key, stretchSep); ok && id != "" {
		if at, err := time.Parse(time.RFC3339Nano, raw); err == nil {
			return id, at, true
		}
	}
	return key, time.Time{}, false
}

// SameWorkerTurn reports whether two keys refer to the same worker stretch.
// When both keys carry an embedded stretch timestamp (open native TurnID across reactive wakes),
// those stretches must match; a closed/legacy bare TurnID matches its open stretch of the same ID.
func SameWorkerTurn(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	idA, stretchA, hasA := unwrapWorkerTurnKey(a)
	idB, stretchB, hasB := unwrapWorkerTurnKey(b)
	if idA != idB {
		return false
	}
	if hasA && hasB {
		return stretchA.Equal(stretchB)
	}
	return true
}

// SameNativeTurn reports whether coordinates a and b (CausalTurn) name one turn of a worker, whichever stretch of the
// to-do's work each was read in: another worker's start and the manager's restart move that.
func SameNativeTurn(a, b string) bool {
	idA, _, _ := unwrapWorkerTurnKey(a)
	idB, _, _ := unwrapWorkerTurnKey(b)
	return idA != "" && idA == idB
}

// MatchWorkerTurn reports whether signalKey is still current for a worker's observed turn and stretch.
func MatchWorkerTurn(signalKey, currentTurnID string, stretch, signalAt time.Time) bool {
	if currentTurnID != "" {
		if signalKey == currentTurnID {
			return true
		}
		id, embedded, hasEmbedded := unwrapWorkerTurnKey(signalKey)
		if id != currentTurnID {
			return false
		}
		if hasEmbedded && !stretch.IsZero() && stretch.After(embedded) {
			return false
		}
		return true
	}
	return signalAt.IsZero() || !stretch.After(signalAt)
}

// SignalConsumesCheck reports whether confirmed delivery of a signal kind supersedes a pending NextCheckAt.
func SignalConsumesCheck(kind string) bool {
	switch kind {
	case "check_due", "worker_stopped", "worker_fault", "worker_input":
		return true
	}
	return false
}

// CanCancelCheck reports whether confirmed delivery of signal (kind, key, signalAt) should clear nextCheckAt.
// Exact check_due matches by deadline key regardless of unrelated UpdatedAt bumps; worker signals rely on the
// persisted ledger UpdatedAt so any newer NextCheckAt survives restarts even after park ends.
func CanCancelCheck(kind, key string, nextCheckAt *time.Time, updatedAt, signalAt time.Time) bool {
	if nextCheckAt == nil || !SignalConsumesCheck(kind) {
		return false
	}
	if kind == "check_due" {
		return CheckKey(*nextCheckAt) == key
	}
	return signalAt.IsZero() || updatedAt.IsZero() || !updatedAt.After(signalAt)
}
