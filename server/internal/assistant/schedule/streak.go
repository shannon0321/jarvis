package schedule

import "slices"

// CountsForStreak: whether r is one of the runs a streak counts (#4658). A failed "Run now" is answered in the app, and an
// automatic retry that failed is the same failure once more (ScheduleRun.RetryAt): neither counts. A not-ready skip
// waits silently for its computer or model, so it neither counts nor ends the streak. An owner skip
// was intentional and does not count either. Any run that went
// through, a retry or a "Run now" included, ends the streak: the task works.
func CountsForStreak(r ScheduleRun) bool {
	return r.Status == RunOK || !r.Manual && !r.Retried && !r.NotReady && !r.ConditionSkipped && !r.OwnerSkipped && !r.BusySkipped
}

// runStreak counts ref's latest runs in a row that did not go through and says whether the user was told about them.
// A run still going may go through yet: the count starts after it, and it joins the streak if it fails.
func runStreak(runs []ScheduleRun, ref string) (n int, told bool) {
	for _, r := range slices.Backward(runs) {
		if r.RefID != ref {
			continue
		}
		// Ended: the task was turned off on purpose, the misses before that are a finished story.
		if r.Ended || r.Phase != "" || r.Status == RunOK {
			break
		}
		if CountsForStreak(r) {
			n++
			told = told || r.StreakTold
		}
	}
	return n, told
}

// tellStreak marks runs[i], just settled, as part of its repeating task's streak and says whether to tell the user now:
// the streak has reached StreakLimit and nobody was told yet. Every later run of a told streak carries the mark, so it
// outlives the run that told it. The count can jump past the limit when a run fails after a later one was skipped
// (#4785). The schedule is locked.
func (sc *schedule) tellStreak(runs []ScheduleRun, i int) (t Task, n int, tell bool) {
	r := &runs[i]
	j := sc.indexLocked(r.RefID)
	if r.Ended || r.Phase != "" || r.Status == RunOK || !CountsForStreak(*r) || j < 0 || sc.tasks[j].Repeat == RepeatOnce {
		return Task{}, 0, false
	}
	n, told := runStreak(runs, r.RefID)
	if n < StreakLimit {
		return Task{}, 0, false
	}
	r.StreakTold = true
	return sc.tasks[j], n, !told
}

// StreakLimit: how many runs in a row a repeating task may fail or be skipped before the user is told (#4658). A
// nightly task skipped five nights in a row was only five lines in the run history nobody reads; three is late
// enough to be a real problem and early enough to act on.
const StreakLimit = 3
