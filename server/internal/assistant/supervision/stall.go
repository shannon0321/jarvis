package supervision

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// ---- zero silent stalls: an open task always has something that moves it ----
//
// Every open, unfinished task must hold at least one of four things, or it is stalled: (1) a bound worker Agent its
// computer lists running now; (2) a legal wait on something outside its Agents (a park, a durable external condition,
// open after prerequisites), not overdue; (3) a wait on the owner (needs_user, an open question or gate); (4) a check
// still ahead (NextCheckAt) with its supervisor alive. The supervision watch evaluates the invariant every tick,
// whatever the control phase says (a quiescent phase must not hide a lost worker), and acts on a violation at once.

// The kinds of outside dependency older callers name in a task_review wait (Wait.On), still read: each marks the wait
// outside the task's Agents, and predecessor goes with After. A wait now says what it waits on in its own words (Gate).
const (
	WaitPRMerge          = "pr_merge"
	WaitCI               = "ci"
	WaitUser             = "user"
	WaitPredecessor      = "predecessor"
	WaitExternalApproval = "external_approval"
)

// ExternalWaits are the Wait.On values task_review still accepts from older callers.
var ExternalWaits = []string{WaitPRMerge, WaitCI, WaitUser, WaitPredecessor, WaitExternalApproval}

// External reports whether w waits on something outside the task's Agents: it names that outside (a label, who holds
// it, a link or a watch; a summary alone says what a check looks for), or, from an older caller, an On kind.
func (w Wait) External() bool {
	g := w.Gate()
	return g.Label != "" || g.Actor != "" || g.Link != "" || g.Watch != "" || g.RoomID != "" || slices.Contains(ExternalWaits, strings.TrimSpace(w.On))
}

// LiveSession reports whether worker session c is running now as its computer lists it: working, blocked on input,
// running background work, or starting. An archived, stopped, interrupted or offline session is not.
func LiveSession(c proto.Session) bool {
	if c.Archived || c.Status == proto.StatusOffline || c.Status == proto.StatusInterrupted {
		return false
	}
	return c.Status == proto.StatusWorking || c.Status == proto.StatusBlocked || c.BackgroundWorking || c.Starting ||
		c.State == proto.StateWorking
}

// CountLive counts the live sessions among sessions (LiveSession).
func CountLive(sessions []proto.Session) int {
	return CountActive(sessions, LiveSession)
}

// Stall reasons (stable: the apps and the [Tasks Watch] line branch on them).
const (
	StallWorkerOffline     = "worker_offline"
	StallWorkerInterrupted = "worker_interrupted"
	StallNoWorker          = "no_worker"
	StallSupervisorIdle    = "supervisor_idle"
	StallSupervisorGone    = "supervisor_gone"
	StallWaitOverdue       = "wait_overdue"
	// StallSupervisionStopped: the circuit breaker is open (Breaker), so nothing wakes for the to-do on its own.
	StallSupervisionStopped = "supervision_stopped"
)

// LostFault reports whether a worker_fault's kind is a bound worker lost unexpectedly (WorkerLost) or the stall
// watch's wake or escalation: never dropped for a durable external condition or a quiescent phase.
func LostFault(kind string) bool {
	return kind == StallWorkerOffline || kind == StallWorkerInterrupted || kind == FaultTaskStalled
}

// FaultTaskStalled is the worker_fault kind of the stall watch's wake of a supervisor and of its one-line escalation to
// Main for a task its supervisor did not recover.
const FaultTaskStalled = "task_stalled"

// WorkerStallReason identifies stalls that a worker's recovery can clear. A
// supervisor outage or a stopped supervision loop can persist while work runs.
func (g Signal) WorkerStallReason() string {
	if g.FaultKind != FaultTaskStalled {
		return g.FaultKind
	}
	key, ok := strings.CutPrefix(strings.TrimPrefix(g.Key, "task-"), "stalled:")
	if !ok {
		return "" // a separate alert, such as a queued start waiting for its computer
	}
	reason, _, _ := strings.Cut(key, "@")
	if reason == StallSupervisorGone || reason == StallSupervisionStopped {
		return ""
	}
	return reason
}

// WorkerLost reports whether a bound worker session's move from row was to row now is an unexpected loss of its run,
// and which: from working, blocked or background work to offline or interrupted. A stop or retire the hub or its owner
// asked for (an owner's stop, an idle or completed-task retire, an exit, an archive) is no loss.
func WorkerLost(was, now proto.Session) (string, bool) {
	busy := was.Status == proto.StatusWorking || was.Status == proto.StatusBlocked || was.BackgroundWorking
	switch {
	case !busy || StoppedOnPurpose(now):
		return "", false
	case now.Status == proto.StatusOffline:
		return StallWorkerOffline, true
	case now.Status == proto.StatusInterrupted:
		return StallWorkerInterrupted, true
	}
	return "", false
}

// StoppedOnPurpose reports whether session c ended because someone asked: an owner's stop, an idle or completed-task
// retire, an exit, or an archive. Such an end is no loss.
func StoppedOnPurpose(c proto.Session) bool {
	if c.Archived {
		return true
	}
	return c.Capabilities != nil && slices.Contains([]proto.StopCause{proto.StopUser, proto.StopIdle, proto.StopTaskCompleted, proto.StopExit}, c.Capabilities.StopCause)
}

// LostCooldown is the least time between two loss signals for the same worker session: a flapping link is told once.
const LostCooldown = 2 * time.Minute

// Debounce lets one event per key through every cooldown. The zero value is ready.
type Debounce struct {
	mu   sync.Mutex
	last map[string]time.Time
}

// Allow reports whether key may fire at now, and records it when it may.
func (d *Debounce) Allow(key string, now time.Time, cooldown time.Duration) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	if at, ok := d.last[key]; ok && now.Sub(at) < cooldown {
		return false
	}
	if d.last == nil {
		d.last = map[string]time.Time{}
	}
	for k, at := range d.last { // bounded: entries older than a cooldown say nothing any more
		if now.Sub(at) >= cooldown {
			delete(d.last, k)
		}
	}
	d.last[key] = now
	return true
}

// WorkerFacts reads a task's bound worker Agents: bound rows not released, of which pending were linked too recently for
// their computer to list them yet, and sessions as their computers list them now. live counts the running ones
// (pending ones included); lost says why none runs when every bound worker was lost rather than stopped.
func WorkerFacts(bound, pending int, sessions []proto.Session) (live int, lost string) {
	live = CountLive(sessions) + pending
	if bound == 0 || live > 0 {
		return live, ""
	}
	if slices.ContainsFunc(sessions, StoppedOnPurpose) {
		return 0, "" // one was stopped on purpose: the rest is its supervisor's or owner's call
	}
	if slices.ContainsFunc(sessions, func(c proto.Session) bool { return c.Status == proto.StatusInterrupted }) {
		return 0, StallWorkerInterrupted
	}
	if len(sessions) < bound || slices.ContainsFunc(sessions, func(c proto.Session) bool { return c.Status == proto.StatusOffline }) {
		return 0, StallWorkerOffline // a computer that does not answer lists nothing
	}
	return 0, ""
}

// SupervisorAlive reports whether a message can reach the assigned session.
func SupervisorAlive(sessions []proto.Session, id string) bool {
	return SupervisorSession(sessions, id) != nil
}

// SupervisorSession retains a quiet runner handoff when the Node authorizes
// session.send to resume it. A missing row grants no such authority.
func SupervisorSession(sessions []proto.Session, id string) *proto.Session {
	i := slices.IndexFunc(sessions, func(c proto.Session) bool { return c.SessionID == id })
	if i < 0 || sessions[i].Archived || sessions[i].Status == proto.StatusInterrupted {
		return nil
	}
	c := &sessions[i]
	if c.Status == proto.StatusOffline && (c.Capabilities == nil || !c.Capabilities.Send || !c.Capabilities.ResumeBy.Has(proto.ActorSupervisor)) {
		return nil
	}
	return c
}

// TrailingNoEffect counts the latest finished supervision runs in a row that changed nothing on the task.
func TrailingNoEffect(runs []Run) int {
	n := 0
	for i := len(runs) - 1; i >= 0 && runs[i].Summary.Action == NoEffect; i-- {
		n++
	}
	return n
}

// WaitOverdueAfter is how long past its time a legal wait may stay unanswered before the task counts as stalled.
const WaitOverdueAfter = 10 * time.Minute

// StallFacts are what the supervision watch knows of one open task at Now.
type StallFacts struct {
	Now        time.Time
	Supervised bool
	Live       int    // bound worker Agents running now (WorkerFacts)
	Lost       string // every bound worker lost: StallWorkerOffline or StallWorkerInterrupted
	// Unlisted: a bound worker's computer has not said what it runs since the manager started, or connected a moment ago
	// and shows none: whether a worker runs is unknown, so none is missing and Live is no count.
	Unlisted  bool
	OwnerWait bool // an open question to Main or the owner, an interaction or execution gate
	// Asked: Persona put a question about it to the owner, who has it still or answered within the last StallGrace. What
	// comes next is the answer and what its supervisor makes of it (SupervisorWorks); it excuses no other stall.
	Asked bool
	// ExternalWait: a wait on something outside its Agents: a park naming an outside dependency (not the date alone),
	// a durable external condition, open after prerequisites, or a start queued for capacity.
	ExternalWait bool
	WaitUntil    time.Time
	NextCheckAt  *time.Time
	// Undelivered: since when a signal about the task has waited for its supervisor Agent, which could not be told; zero
	// when none does. Whatever its worker does, nobody judges it then.
	Undelivered time.Time
	// Unstarted: a dispatched task with no ledger, no Agent and no start queued: nobody has it.
	Unstarted bool
	// SupervisorLive: its supervisor can take a message now (Main always can; a supervisor Agent while listed).
	SupervisorLive     bool
	SupervisorUnlisted bool   // the list cannot establish whether the supervisor is missing
	SupervisorWorks    bool   // it is in a turn now
	SupervisorSession  string // its supervisor's session id, so SupervisorTurnEnded can drop an asked hold on turn end
	// Busy: something already carries it: a supervision run in progress, a signal pending for it or
	// a close in progress. It is not stalled while busy, but what was done about the stall is remembered.
	Busy       bool
	ReviewOwed bool // the seat counts reminders for delivered work independently of recovery
	NoEffect   int  // TrailingNoEffect of its runs
	// LastActive is when its bound workers last moved as listed (LastActive), and Settle how long a turn's end stays
	// still before its worker_stopped is raised: until StallSettleGrace past both, a worker's stop is being settled.
	LastActive time.Time
	Settle     time.Duration
	// StoppedAt: since when the circuit breaker has been open (Breaker.Stopped); zero while it is closed.
	StoppedAt time.Time
}

// LastActive is when sessions last moved as their computers list them (updated, changed state, completed a turn):
// the latest such time not after now, since a computer's clock ahead of the manager's says nothing; zero when none
// says.
func LastActive(sessions []proto.Session, now time.Time) time.Time {
	var at time.Time
	for _, c := range sessions {
		stamps := []time.Time{c.UpdatedAt, c.StateSince}
		if c.CompletedAt != nil {
			stamps = append(stamps, *c.CompletedAt)
		}
		for _, t := range stamps {
			if t.After(at) && !t.After(now) {
				at = t
			}
		}
	}
	return at
}

// Stalled says why open task f violates the invariant; "" when it holds. Busy is the watch's to weigh (StallBook).
// A wait or a check counts only until WaitOverdueAfter past its time: one nothing answered by then holds nothing.
func Stalled(f StallFacts) string {
	supervisorGone := !f.SupervisorLive && !f.SupervisorUnlisted
	switch {
	case f.OwnerWait:
		return ""
	case !f.StoppedAt.IsZero():
		return StallSupervisionStopped // a live worker does not matter: nothing wakes its supervisor any more
	case !f.Undelivered.IsZero():
		if supervisorGone {
			return StallSupervisorGone
		}
		if f.Now.Sub(f.Undelivered) < StallRecoverWithin {
			return ""
		}
		return StallWaitOverdue // delivery timed out without proof the supervisor is gone
	case f.Live > 0 || f.Unlisted:
		return ""
	}
	overdue := func(at time.Time) bool { return !f.Now.Before(at.Add(WaitOverdueAfter)) }
	if f.ExternalWait && (f.WaitUntil.IsZero() || !overdue(f.WaitUntil)) {
		return "" // a lost worker does not matter while the task legally waits on something outside
	}
	switch {
	case f.Lost != "":
		return f.Lost // a park on the date alone (no outside dependency) never excuses a lost worker
	case f.Unstarted && !f.Asked:
		return StallNoWorker
	case !f.Supervised:
		return "" // a stopped worker of an unsupervised task waits on its owner to look
	case supervisorGone:
		return StallSupervisorGone
	case f.ExternalWait:
		return StallWaitOverdue // ahead of NextCheckAt, which its park set to the same time
	case f.NextCheckAt != nil && !overdue(*f.NextCheckAt):
		return "" // its check is ahead, or due now (the watch fires it this tick)
	case f.NextCheckAt != nil:
		return StallWaitOverdue // its check came due long ago and nothing answered it
	case f.Asked:
		return ""
	case f.NoEffect > 0:
		return StallSupervisorIdle
	}
	return StallNoWorker
}

// StallAction is what the watch does about a stall on this pass.
type StallAction int

const (
	StallHold           StallAction = iota // told already: nothing new this pass
	StallWakeSupervisor                    // wake its supervisor now, whatever NextCheckAt says
	StallEscalateMain                      // one high-priority task_stalled line to Main
)

// StallRecoverWithin is how long a supervisor has to recover a task whose workers were lost, or to come back itself,
// before Main hears of it.
const StallRecoverWithin = 5 * time.Minute

// StallGrace is how long a stall that is no lost worker (nor an idle supervisor: StallSettleGrace) must last before the
// watch acts: a worker's stop and its signal reaching the outbox are seconds apart, and a computer reconnects in moments.
const StallGrace = time.Minute

// StallSettleGrace is how long past a worker's last move and its turn's settle time (StallFacts.Settle) a stall its
// worker_stopped may yet clear is not acted on, and the least an idle supervisor's stall or an unsupervised task's lost
// worker lasts before task_stalled is raised: a stop and its worker_stopped are seconds apart, and a stall of no length
// is none.
const StallSettleGrace = 25 * time.Second

// Stall is one stalled task as the watch found it.
type Stall struct {
	Reason    string    `json:"reason"`
	Since     time.Time `json:"since"`
	Escalated bool      `json:"escalated,omitempty"`
	Live      int       `json:"-"`
	woke      bool
	wokeRuns  int
	busy      bool // something carries it this pass: not shown as stalled, its memory kept
}

// StallBook remembers the stalled tasks between passes, and each task's live worker count. The zero value is ready.
type StallBook struct {
	mu    sync.Mutex
	goals map[string]*goalReminders
	now   map[string]Stall
	live  map[string]int
	lost  map[string]time.Time // since when every bound worker of a task has been missing (LostFor)
	asked map[string]string    // tasks the owner was asked about whose supervisor (session id) has worked on since (StallFacts.Asked)
}

// LostFor is how long task id's bound workers have all been missing at now, however often their computers connected
// again meanwhile; 0 when one is there (lost false), which ends the stretch.
func (b *StallBook) LostFor(id string, lost bool, now time.Time) time.Duration {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !lost {
		delete(b.lost, id)
		return 0
	}
	since, seen := b.lost[id]
	if !seen {
		if b.lost == nil {
			b.lost = map[string]time.Time{}
		}
		b.lost[id], since = now, now
	}
	return now.Sub(since)
}

// Observe records task id's facts at f.Now and answers what to do. A stall something carries for now (f.Busy, or a
// worker's stop being settled) keeps what was done about it, so a supervisor's run that changes nothing counts toward
// escalation; a cleared one is forgotten. Nothing but a lost worker's wake is raised for a stall younger than its grace.
func (b *StallBook) Observe(id string, f StallFacts) (Stall, StallAction) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.live == nil {
		b.now, b.live, b.asked = map[string]Stall{}, map[string]int{}, map[string]string{}
	}
	if f.Asked {
		b.asked[id] = f.SupervisorSession
	} else if f.SupervisorWorks {
		_, f.Asked = b.asked[id] // the turn that takes the answer in is not over
	} else {
		delete(b.asked, id)
	}
	waiting := !f.Undelivered.IsZero()
	f.Busy = f.Busy && !waiting // a signal its supervisor could not be told carries nothing
	reason := Stalled(f)
	lost := reason == StallWorkerOffline || reason == StallWorkerInterrupted
	// A worker's stop being settled: its worker_stopped may yet move the task (not a lost worker, nor a gone supervisor).
	settling := !waiting && !lost && reason != StallSupervisorGone && reason != StallSupervisionStopped && f.Now.Before(f.LastActive.Add(f.Settle+StallSettleGrace))
	busy := f.Busy || settling
	if b.live[id] = f.Live; f.Unlisted {
		delete(b.live, id)
	}
	st, seen := b.now[id]
	if reason == "" || f.Busy && !seen {
		delete(b.now, id)
		return Stall{}, StallHold
	}
	if waiting && reason != StallSupervisionStopped {
		// The same delivery can outlast a change in the supervisor's activity.
		st = Stall{Reason: reason, Since: f.Undelivered.UTC(), Escalated: st.Escalated && st.Since.Equal(f.Undelivered)}
	} else if !seen || st.Reason != reason && !busy {
		st = Stall{Reason: reason, Since: f.Now.UTC()}
		if settling && f.LastActive.Before(f.Now) {
			st.Since = f.LastActive.UTC() // it stalled when its workers stopped
		}
	}
	st.Live, st.busy = f.Live, busy
	if st.Reason == StallSupervisionStopped {
		st.Since = f.StoppedAt.UTC()
	}
	action, age, grace := StallHold, f.Now.Sub(st.Since), StallGrace
	switch {
	case f.Unstarted: // its start may be under way
		grace = StallRecoverWithin
	case reason == StallSupervisorIdle || !f.Supervised:
		grace = StallSettleGrace
	}
	switch {
	case st.Escalated || busy || f.ReviewOwed && !waiting:
	case reason == StallSupervisionStopped: // the breaker's own stop: no more wakes, one line to Main at once
		action, st.Escalated = StallEscalateMain, true
	case waiting || reason == StallSupervisorGone: // alert Main once if delivery or the supervisor stays unavailable
		if age >= StallRecoverWithin {
			action, st.Escalated = StallEscalateMain, true
		}
	case (!lost || !f.Supervised) && age < grace:
	case !f.Supervised:
		action, st.Escalated = StallEscalateMain, true
	case !st.woke:
		action, st.woke, st.wokeRuns = StallWakeSupervisor, true, f.NoEffect
	case reason == StallSupervisorIdle && f.NoEffect >= max(2, st.wokeRuns+1),
		reason != StallSupervisorIdle && age >= StallRecoverWithin:
		action, st.Escalated = StallEscalateMain, true
	}
	b.now[id] = st
	return st, action
}

// SupervisorTurnEnded ends any asked-answer turn hold held by supervisor session so back-to-back unrelated turns
// cannot carry the previous answer turn's hold across ticks.
func (b *StallBook) SupervisorTurnEnded(session string) {
	if session == "" {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	for id, sup := range b.asked {
		if sup == session {
			delete(b.asked, id)
		}
	}
}

// Keep drops every task but those open now.
func (b *StallBook) Keep(open func(id string) bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for id := range b.now {
		if !open(id) {
			delete(b.now, id)
		}
	}
	for id := range b.live {
		if !open(id) {
			delete(b.live, id)
		}
	}
	for id := range b.lost {
		if !open(id) {
			delete(b.lost, id)
		}
	}
	for id := range b.asked {
		if !open(id) {
			delete(b.asked, id)
		}
	}
}

// Of is task id's stall as the last pass found it.
func (b *StallBook) Of(id string) (Stall, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	st, ok := b.now[id]
	return st, ok && !st.busy
}

// Words is task id's stall in a few words and how long it lasted ("worker offline 17m"); "" when it is not stalled.
func (b *StallBook) Words(id string, now time.Time) string {
	if st, ok := b.Of(id); ok {
		return StallWords(st.Reason) + " " + Ago(st.Since, now)
	}
	return ""
}

// InvalidateLive retires an old sample after a binding change or stop. When
// the only worker has stopped the new count is known until the next poll.
func (b *StallBook) InvalidateLive(id string, soleStopped bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if soleStopped && b.live != nil {
		b.live[id] = 0
	} else {
		delete(b.live, id)
	}
}

// Live is task id's live worker count as the last pass found it; known is false before a pass looked at it.
func (b *StallBook) Live(id string) (n int, known bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	n, known = b.live[id]
	return n, known
}

// All are the stalled tasks by id, oldest stall first.
func (b *StallBook) All() []StalledTask {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]StalledTask, 0, len(b.now))
	for id, st := range b.now {
		if !st.busy {
			out = append(out, StalledTask{ID: id, Stall: st})
		}
	}
	slices.SortFunc(out, func(a, b StalledTask) int { return cmp.Or(a.Since.Compare(b.Since), strings.Compare(a.ID, b.ID)) })
	return out
}

// StalledTask is one entry of StallBook.All.
type StalledTask struct {
	ID string
	Stall
}

// Words is the stall in a few words (StallWords).
func (st Stall) Words() string { return StallWords(st.Reason) }

// StallWords is reason in a few words, for a model's line and the supervisor's notice.
func StallWords(reason string) string {
	switch reason {
	case StallWorkerOffline:
		return "worker offline"
	case StallWorkerInterrupted:
		return "worker interrupted"
	case StallSupervisorIdle:
		return "supervisor idle, no check set"
	case StallSupervisorGone:
		return "supervisor gone"
	case StallWaitOverdue:
		return "wait overdue"
	case StallSupervisionStopped:
		return "automatic supervision stopped"
	}
	return "no worker"
}

// StallDetail is the one line its supervisor or Main reads with a stall's signal.
func StallDetail(st Stall, now time.Time) string {
	if st.Reason == StallSupervisionStopped {
		return fmt.Sprintf("stalled: %s %s ago after %d supervision runs in a row changed nothing; nothing wakes it again until a review, a spec change or new work by its Agent",
			StallWords(st.Reason), Ago(st.Since, now), NoEffectCap)
	}
	return fmt.Sprintf("stalled: %s for %s; nothing moves this open task (no live worker, no valid wait, no check ahead)",
		StallWords(st.Reason), Ago(st.Since, now))
}

// Ago is how long since at, in whole seconds, minutes, hours or days ("25s", "17m", "3h", "2d").
func Ago(at, now time.Time) string {
	d := max(now.Sub(at), 0)
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d/time.Second))
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d/time.Minute))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh", int(d/time.Hour))
	}
	return fmt.Sprintf("%dd", int(d/(24*time.Hour)))
}
