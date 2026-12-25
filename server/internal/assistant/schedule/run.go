package schedule

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// A run is one record of the history from the moment it is admitted until it is settled:
//
//	starting ──► running ──► ok / failed
//	    └─────────────────► failed (perhaps with RetryAt) / skipped
//
// What it still owes (its delivery, its outcome, its retry, the state it hands to the next run) is on that record and
// saved with it, so a restarted manager reads the records and carries on (resumeRuns).
const (
	// PhaseStarting: admitted, its message is going out. A task has one such run at most.
	PhaseStarting = "starting"
	// PhaseRunning: its conversation has the message. Its status already reads ok, which is all a reader from before
	// the phase knows; the watcher (WatchRun) settles it.
	PhaseRunning = "running"
	// phaseInterrupted: starting when the manager stopped. Whether its message went out is not known, so it is never
	// sent again: resumeRuns settles it.
	phaseInterrupted = "interrupted"
)

const (
	// RunWatchTimeout is how long a run is followed after its conversation was last seen active, and how long a run
	// that ended may still stage its state from a later turn.
	RunWatchTimeout = 30 * time.Minute
	// RunMaxWatch bounds a watch however long its conversation stays active or waits for the owner.
	RunMaxWatch = 24 * time.Hour
	// RunRetryDelay is how long after a run that did not start its one automatic retry goes (ScheduleRun.RetryAt). The
	// scheduler starts it and first checks what the owner did meanwhile (retryCancelled).
	RunRetryDelay = 3 * time.Minute
)

// ErrTaskBusy: the task's last run is still going; this one is skipped (and recorded) rather than queued behind it.
var ErrTaskBusy = i18n.Err("assistant-schedule.busy_skipped")

// ErrNotReady: what the run needs is not set up or not reachable yet.
var ErrNotReady = i18n.Err("assistant-schedule.not_ready_skipped")

// ErrInterrupted: the manager stopped while the run's message was going out.
var ErrInterrupted = i18n.Err("assistant-schedule.interrupted")

var errRunUnsettled = errors.New("the run ended without an outcome")

// open: the run still owes something, so the history keeps it whatever its age.
func (r ScheduleRun) open() bool { return r.Phase != "" || r.State != nil || !r.RetryAt.IsZero() }

// Public is the run as clients get it.
func (r ScheduleRun) Public() ScheduleRun {
	r.State, r.Queued = nil, false
	return r
}

func runIndex(runs []ScheduleRun, id string) int {
	return slices.IndexFunc(runs, func(r ScheduleRun) bool { return r.ID == id })
}

func startingRun(runs []ScheduleRun, task string) bool {
	return slices.ContainsFunc(runs, func(r ScheduleRun) bool { return r.RefID == task && r.Phase == PhaseStarting })
}

// putRun replaces the record with r's id or appends r, keeping MaxRuns settled ones. What the record gathered while the
// caller held its copy of the run stays.
func putRun(runs []ScheduleRun, r ScheduleRun) []ScheduleRun {
	if i := runIndex(runs, r.ID); i >= 0 {
		r.State, r.Reported, r.StreakTold = runs[i].State, runs[i].Reported, runs[i].StreakTold
		runs[i] = r
		return runs
	}
	runs = append(runs, r)
	excess := len(runs) - MaxRuns
	return slices.DeleteFunc(runs, func(r ScheduleRun) bool {
		if excess <= 0 || r.open() {
			return false
		}
		excess--
		return true
	})
}

func (s *Domain) newRun(t Task, due, now time.Time, manual, retried bool) ScheduleRun {
	return ScheduleRun{ID: "run_" + s.deps.NewID(12), Kind: t.Kind(), RefID: t.ID, Title: t.Label(), Due: due.UTC(), At: s.deps.Clock.Now().UTC(),
		Manual: manual, Status: RunOK, Retried: retried, StartedAt: now.UTC(), Phase: PhaseStarting}
}

// skipped is run settled as skipped for why, in the owner's language.
func (s *Domain) skipped(run ScheduleRun, why error) ScheduleRun {
	run.Phase, run.Status, run.Error = "", RunSkipped, i18n.Localize(why, s.deps.Language(context.Background()))
	run.NotReady = errors.Is(why, ErrNotReady)
	return run
}

// RunTask admits one run of t and sends it, as "Run now" does. A one-off that is due is used up in the write that records
// the run, so a failed save sends nothing; one set for later ends once this run has gone (recordRun), and still goes at
// its time when it has not. now is when it starts; due is when it was meant to.
func (s *Domain) RunTask(t Task, due, now time.Time, manual, retried bool) (proto.Session, error) {
	sc, err := s.lockedSchedule(context.Background())
	if err != nil {
		return proto.Session{}, err
	}
	run := s.newRun(t, due, now, manual, retried)
	if startingRun(sc.runs, t.ID) {
		sc.mu.Unlock()
		return proto.Session{}, s.SkipRun(run, ErrTaskBusy)
	}
	tasks := slices.Clone(sc.tasks)
	if i := sc.indexLocked(t.ID); i >= 0 {
		tasks[i].Started(now)
		if t.Repeat == RepeatOnce && !t.At.After(now) {
			tasks[i].Enabled = false // its time has come: this run is that one
		}
	}
	err = s.saveLocked(sc, change{tasks: tasks, runs: putRun(slices.Clone(sc.runs), run)})
	sc.mu.Unlock()
	if err != nil {
		return proto.Session{}, err
	}
	s.BroadcastSchedule()
	return s.dispatch(t, run)
}

// dispatch sends an admitted run. Every path of the host settles it or marks it running; one that did neither is
// settled here, so a run is never left starting and its task never blocked.
func (s *Domain) dispatch(t Task, run ScheduleRun) (proto.Session, error) {
	sess, err := s.deps.Dispatch.DispatchTask(t, run)
	if cur, ok := s.run(run.ID); ok && cur.Phase == PhaseStarting {
		cur.Phase, cur.Status, cur.Error, cur.DeliveryUnknown = "", RunFailed, errors.Join(errRunUnsettled, err).Error(), true
		s.RecordRun(cur)
	}
	return sess, err
}

func (s *Domain) run(id string) (ScheduleRun, bool) {
	sc, err := s.lockedSchedule(context.Background())
	if err != nil {
		return ScheduleRun{}, false
	}
	defer sc.mu.Unlock()
	if i := runIndex(sc.runs, id); i >= 0 {
		return sc.runs[i], true
	}
	return ScheduleRun{}, false
}

// RecordRun writes where a run stands now: sent (PhaseRunning) or settled. It updates the task's last status unless a
// newer run has started since this one: a slow run must not overwrite the status of the run or skip after it (#556).
func (s *Domain) RecordRun(r ScheduleRun) string {
	id, _ := s.recordRun(r, true)
	return id
}

// UpdateRun settles a recorded run and returns whether it pushed the streak notice (#4658), which then stands for the
// run's own failure push; false when the notice was left out (a muted conversation, #4785), so that push still goes.
func (s *Domain) UpdateRun(r ScheduleRun, status, errText string, suppressPush ...bool) bool {
	cur, ok := s.run(r.ID)
	if !ok {
		return false
	}
	cur.Phase, cur.Status, cur.Error = "", status, errText
	_, told := s.recordRun(cur, !slices.Contains(suppressPush, true))
	return told
}

func (s *Domain) recordRun(r ScheduleRun, push bool) (id string, told bool) {
	if r.ID == "" {
		r.ID = "run_" + s.deps.NewID(4)
	}
	sc, err := s.lockedSchedule(context.Background())
	if err != nil {
		s.deps.Logf("schedule run %s %s not recorded: %v", r.Kind, r.RefID, err)
		return "", false
	}
	sc.runs = putRun(sc.runs, r)
	i := runIndex(sc.runs, r.ID)
	switch {
	case r.Phase == PhaseRunning:
		sc.runs[i].State = sc.runs[i].State.sentTo(r)
		closeEarlierState(sc.runs, i)
	case r.Phase == "" && r.Status != RunOK:
		sc.runs[i].State = nil // a run that did not go through hands on nothing
	}
	if j := sc.indexLocked(r.RefID); j >= 0 && (r.StartedAt.IsZero() || !sc.tasks[j].LastRun.After(r.StartedAt)) {
		t := &sc.tasks[j]
		t.ended(r.Status, r.Error, r.StartedAt)
		if t.Repeat == RepeatOnce && (r.Phase == PhaseRunning || r.DeliveryUnknown) && !t.ArmedAt.After(r.StartedAt) {
			t.Enabled = false // it went, or may have: never a second time, unless it was given a new time meanwhile
		}
		if r.SessionID != "" {
			t.LastSessionID = r.SessionID
		}
		// Learn the observed identity on a successful resume. Keep the last observation through an outage
		// and leave an in-flight "New chat next time" intact.
		if r.Conversation == "resumed" && r.Execution != nil && r.Execution.Fingerprint != "" &&
			r.SessionID == t.RunSessionID && r.MachineID == t.RunMachineID &&
			(t.RunExecution == nil || t.RunExecution.BindingFingerprint == "" || t.RunExecution.Fingerprint == "") {
			t.RunExecution = r.Execution
		}
	}
	task, n, tell := sc.tellStreak(sc.runs, i)
	r = sc.runs[i]
	// The work already happened: its outcome stays in memory when the write fails, and the next save writes it.
	_ = s.saveLocked(sc, change{tasks: sc.tasks, runs: sc.runs})
	sc.mu.Unlock()
	s.BroadcastSchedule()
	return r.ID, tell && push && s.deps.Dispatch.PushStreak(task, n, r)
}

// SkipRun records run as skipped for why, which it returns.
func (s *Domain) SkipRun(run ScheduleRun, why error) error {
	s.RecordRun(s.skipped(run, why))
	return why
}

// RunReported notes that the run's Agent told the owner itself, so its final reply is not pushed as well.
func (s *Domain) RunReported(id string) {
	s.changeRun(id, func(r *ScheduleRun) { r.Reported = true })
}

func (s *Domain) changeRun(id string, edit func(*ScheduleRun)) {
	sc, err := s.lockedSchedule(context.Background())
	if err != nil {
		return
	}
	i := runIndex(sc.runs, id)
	if i >= 0 {
		edit(&sc.runs[i])
		_ = s.saveLocked(sc, change{runs: sc.runs})
	}
	sc.mu.Unlock()
	if i >= 0 {
		s.BroadcastSchedule()
	}
}

// retryCancelled is why the retry of failed, due at now, does not go ("" when it does). cur is the task now (found:
// false when it was deleted); runs is the history, newest last. The failure push sends the owner to the task, and what
// they did there wins (#5320).
//   - Another run of the task is going out or went out after the failed one (a Run now, or its next time): it already
//     ran again. A run confirmed not started or skipped did nothing, so the retry still goes. A lost receipt is not
//     that proof.
//   - A one-off is switched on again with its time after now (moved later, or earlier but still ahead): the
//     scheduler runs it then. A one-off that is due is off (RunDue), so being on again means the owner set it.
//   - A repeating task switched off. (A repeating task's next time is always ahead, so its time says nothing.)
//   - A calendar task's retry found this late (DailyCatchUp), after the manager was down.
func retryCancelled(cur Task, found bool, failed ScheduleRun, runs []ScheduleRun, now time.Time) string {
	if !found {
		return "deleted"
	}
	for _, r := range slices.Backward(runs) {
		if r.RefID == cur.ID && r.At.After(failed.At) && r.Status != RunSkipped && (r.SessionID != "" || r.DeliveryUnknown || r.Phase != "") {
			return "run again"
		}
	}
	if cur.Repeat == RepeatOnce {
		if cur.Enabled && cur.At.After(now) {
			return "moved to " + cur.At.UTC().Format(time.RFC3339)
		}
		return ""
	}
	if !cur.Enabled {
		return "switched off"
	}
	if cur.Calendar() && !failed.RetryAt.IsZero() && now.Sub(failed.RetryAt) >= DailyCatchUp {
		return "past its time"
	}
	return ""
}

// resumeRuns takes over the runs the manager before this one left open. One whose message was going out may or may not
// have been delivered: it is settled as failed and not sent again. One that was sent is watched on.
func (s *Domain) resumeRuns(ctx context.Context, ids []string) {
	for _, id := range ids {
		run, ok := s.run(id)
		if !ok {
			continue
		}
		t, found, _ := s.ReadTask(ctx, run.RefID)
		switch {
		case run.Phase == phaseInterrupted:
			run.Phase = ""
			s.deps.Dispatch.RunInterrupted(t, run)
		case !found:
			s.closeRun(id)
		default:
			s.deps.Dispatch.RunResumed(t, run)
			go s.WatchRun(run, t, true)
		}
	}
}

// closeRun ends what is still open on a run its watcher leaves: the outcome stays as it reads, staged state is dropped.
func (s *Domain) closeRun(id string) {
	if r, ok := s.run(id); ok && (r.Phase != "" || r.State != nil) {
		s.changeRun(id, func(r *ScheduleRun) { r.Phase, r.State = "", nil })
	}
}
