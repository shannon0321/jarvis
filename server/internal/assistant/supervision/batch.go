package supervision

import (
	"slices"
	"time"
)

const MaxBatchMinutes = 1440

// BatchMinutes clamps optional routine batching minutes, falling back to 0 on invalid values.
func BatchMinutes(v *int) int {
	if v == nil || *v < 0 || *v > MaxBatchMinutes {
		return 0
	}
	return *v
}

// RoutineCooldown computes the effective per-recipient routine cooldown.
func RoutineCooldown(configured, defaultCap, urgent, every time.Duration) time.Duration {
	if configured > 0 {
		return configured
	}
	return min(defaultCap, 5*min(urgent, every))
}

// BatchDeadline resolves the routine hold deadline for a recipient given cooldown or interval batching.
func BatchDeadline(now, deadline, told time.Time, interval, cooldown time.Duration, earliest time.Time) time.Time {
	if deadline.IsZero() && interval <= 0 && !told.IsZero() {
		deadline = told.Add(cooldown)
	}
	if deadline.IsZero() && interval > 0 {
		anchor := now
		if !earliest.IsZero() && earliest.Before(anchor) {
			anchor = earliest
		}
		deadline = anchor.Add(interval)
	}
	return deadline
}

// EarliestAt returns the earliest non-zero timestamp produced by at across list.
func EarliestAt[S any](list []S, at func(S) time.Time) time.Time {
	var earliest time.Time
	for _, g := range list {
		if ts := at(g); !ts.IsZero() && (earliest.IsZero() || ts.Before(earliest)) {
			earliest = ts
		}
	}
	return earliest
}

// FillDuration returns v when positive, else fallback.
func FillDuration(v, fallback time.Duration) time.Duration {
	if v > 0 {
		return v
	}
	return fallback
}

// MergeSignalSlice overlays b onto a using Signal merge semantics while preserving the caller's signal wrapper type.
// Duplicate check_due signals for the same todo_id are collapsed to the freshest one (highest epoch, then latest At).
func MergeSignalSlice[S any](a, b []S, to func(S) Signal, from func(Signal) S, deliverable func(S) bool, idOf func(S) string) []S {
	out := make([]S, 0, len(a)+len(b))
	add := func(g S) {
		if !deliverable(g) {
			return
		}
		sg := to(g)
		if sg.Kind == "check_due" && sg.Todo != "" {
			if i := slices.IndexFunc(out, func(x S) bool {
				sx := to(x)
				return sx.Kind == "check_due" && sx.Todo == sg.Todo
			}); i >= 0 {
				so := to(out[i])
				if checkDueNewer(sg, so) {
					out[i] = g
				}
				return
			}
		}
		if i := slices.IndexFunc(out, func(x S) bool { return idOf(x) == idOf(g) }); i >= 0 {
			so := to(out[i])
			if sg.Kind == "worker_input" && sg.Report != "" && so.Key != sg.Key {
				g = from(JoinReports(so, sg))
			}
			out[i] = g
		} else {
			out = append(out, g)
		}
	}
	for _, g := range a {
		add(g)
	}
	for _, g := range b {
		add(g)
	}
	return out
}

// checkDueNewer reports whether candidate replaces existing for the same todo_id: higher epoch wins, then equal epoch
// with equal-or-later timestamp wins so stale check_due notices never overwrite a newer check.
func checkDueNewer(candidate, existing Signal) bool {
	if candidate.Epoch != existing.Epoch {
		return candidate.Epoch > existing.Epoch
	}
	if !candidate.At.IsZero() && !existing.At.IsZero() {
		return !candidate.At.Before(existing.At)
	}
	return true
}

// KeepLatest records at as recipient to's time in told when it is later than the one held, and returns told (made when
// nil).
func KeepLatest(told map[string]time.Time, to string, at time.Time) map[string]time.Time {
	if told == nil {
		told = map[string]time.Time{}
	}
	if at.After(told[to]) {
		told[to] = at
	}
	return told
}
