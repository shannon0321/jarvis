package projection

import (
	"slices"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// Who holds an open to-do's next move (TodoSummary.next_actor). The view places a to-do in Needs you exactly when the
// move is the owner's, and every owner queue (the web's entries, dock and board, Main's todo_list needs_owner) reads the
// same answer. The rule, in order:
//
//  1. owner: a decision, a card, held delivery, a failed start or a reply in words waits on the owner (the rows that
//     place it in Needs you or Can wait), a queue decision is pending, or it is the owner's own to-do;
//  2. verified work goes to Main, a submitted review to its keeper even while the worker finishes its turn,
//     and an expired date-only wait returns to its keeper;
//     an interrupted run that still holds it (no other run works or waits, and its supervisor did not park it since)
//     is the owner's when only the owner can recover it or no supervisor is alive, Main's once its supervisor Agent
//     escalated or when Main (a conversation) supervises it, else its supervisor's. A failed start or an interrupted run
//     that is the owner's is Main's from when they gave it to Main until Main has answered (Handed); one after that is
//     theirs again;
//  3. a question the owner was not asked is with whoever holds it: Main once it was passed up, else its supervisor;
//  4. system: the hub retries a failure, waits out a usage limit, or an Agent works on it or wakes itself; while a
//     worker's question is open, its keeper's, who has to answer it (keeper);
//  5. external: it waits on someone else, an outside event, a merge or a date;
//  6. otherwise whoever keeps it (keeper).
//
// A closed to-do has none.

// Who can recover an interrupted run when only the owner can (workerror.RecoverOwner).
const recoverOwner = "owner"

// actor is who holds the move on to-do r placed at p by its own facts; "" when it is closed.
func (r *reading) actor(p placement) string {
	f := r.f
	switch {
	case r.stage() == StageClosed:
		return ""
	case holdsAsks(p.Section) || f.Decisions > 0:
		return assistantwire.TodoNextActorOwner
	case p.Reason == assistantwire.TodoReasonParked && p.Wait != nil && p.Wait.Kind == assistantwire.TodoWaitKindCheck && !r.now.Before(p.Wait.Until):
		return keeper(f)
	case f.Supervision != nil && f.Supervision.State == mainCloseout:
		return assistantwire.TodoNextActorMain
	case p.Reason == assistantwire.TodoReasonAgentRunning && reviewState(f) == reviewPending:
		return keeper(f)
	}
	if p.Reason == assistantwire.TodoReasonQueued {
		if slices.ContainsFunc(f.WaitingOn, func(t assistantwire.TodoDependency) bool { return t.Ended }) {
			return assistantwire.TodoNextActorMain
		}
		return assistantwire.TodoNextActorSystem
	}
	if personal(f) && !r.withMain() {
		return assistantwire.TodoNextActorOwner
	}
	switch p.Reason {
	case assistantwire.TodoReasonInterrupted: // in Working: its supervisor holds it
		_, by, _ := r.cut()
		return by
	case assistantwire.TodoReasonPersonaWorking:
		if _, held := firstRun(r.runs, runHeld); held && !r.withMain() {
			return keeper(f)
		}
		return assistantwire.TodoNextActorMain
	case assistantwire.TodoReasonUsageLimit, assistantwire.TodoReasonBackground, assistantwire.TodoReasonAgentRunning,
		assistantwire.TodoReasonStarting, assistantwire.TodoReasonQueued, assistantwire.TodoReasonTimer, assistantwire.TodoReasonCommand:
		if f.Supervision != nil && f.Supervision.WorkerAsked {
			return keeper(f) // the question is its move, however the worker goes on
		}
		return assistantwire.TodoNextActorSystem
	case assistantwire.TodoReasonParked, assistantwire.TodoReasonSomeoneElse, assistantwire.TodoReasonPrOpen, assistantwire.TodoReasonDelivering,
		assistantwire.TodoReasonDeferred, assistantwire.TodoReasonComputerOffline, assistantwire.TodoReasonScheduledReport:
		return assistantwire.TodoNextActorExternal
	}
	return keeper(f)
}

// personal: the owner's own to-do: nobody dispatched or supervises it, no Agent works on it, and it is no concern
// (which Main reports on).
func personal(f *Facts) bool {
	return f.Origin == "" && f.Supervision == nil && f.Kind != kindConcern &&
		!slices.ContainsFunc(f.Agents, func(a Agent) bool { return a.DismissedAt == nil })
}

// supervisorAgent: a supervisor reference names an Agent (machine/session), not a conversation.
func supervisorAgent(ref string) bool {
	m, s, ok := strings.Cut(ref, "/")
	return ok && m != "" && s != ""
}

// keeper is who keeps to-do f moving when nothing more particular holds it: its supervisor Agent while the stall watch
// reads it alive (else the owner); Main for a to-do a conversation supervises or dispatched, and for a concern; the
// owner for one nobody dispatched.
func keeper(f *Facts) string {
	sv := f.Supervision
	switch {
	case sv != nil && supervisorAgent(sv.Supervisor) && f.SupervisorGone:
		return assistantwire.TodoNextActorOwner
	case sv != nil && supervisorAgent(sv.Supervisor):
		return assistantwire.TodoNextActorSupervisor
	case sv != nil && sv.Supervisor != "", f.Origin != "", f.Kind == kindConcern:
		return assistantwire.TodoNextActorMain
	}
	return assistantwire.TodoNextActorOwner
}

// cutActor is who holds the move on to-do f's run of session sid cut off at since: the owner when only the owner can
// recover its error or nobody supervises the to-do; nobody ("") once its supervisor parked it at or after the cut,
// since the park says what it waits on; Main once a supervisor Agent escalated; else its keeper.
func cutActor(f *Facts, sid string, since time.Time) string {
	sv := f.Supervision
	switch {
	case f.Recovery[sid] == recoverOwner || sv == nil || sv.Supervisor == "":
		return assistantwire.TodoNextActorOwner
	case parkedSince(sv, since):
		return ""
	case sv.Escalation != nil:
		return assistantwire.TodoNextActorMain
	}
	return keeper(f)
}

// parkedSince: the ledger parks the to-do by a parking review at or after at.
func parkedSince(sv *Supervision, at time.Time) bool {
	rv := latestReview(sv)
	return sv.State == reviewParked && sv.Parked != nil && rv != nil && rv.Verdict == reviewParked && !rv.At.Before(at)
}

// cut is the to-do's interrupted run that still holds it and who holds the move on it (cutActor): none while another
// of its runs carries the to-do on.
func (r *reading) cut() (run, string, bool) {
	rn, ok := firstRun(r.runs, runInterrupted)
	if !ok || slices.ContainsFunc(r.runs, func(o run) bool { return carries(o, rn) }) {
		return run{}, "", false
	}
	at := rn.cutAt()
	by := cutActor(r.f, rn.link.SessionID, at)
	if by == assistantwire.TodoNextActorOwner && r.handed(at) {
		by = assistantwire.TodoNextActorMain
	}
	return rn, by, by != ""
}

// Accountable are the sessions of to-do f's runs whose failure is the to-do's: all but a helper's one of its Agents
// started while another run carries the to-do on (carries).
func Accountable(f Facts, now time.Time) (out []proto.Session) {
	runs := activeRuns(&f, now)
	for _, r := range runs {
		if r.link.Source != sourceSpawned || !slices.ContainsFunc(runs, func(o run) bool { return carries(o, r) }) {
			out = append(out, *r.s)
		}
	}
	return out
}

// carries: run o works or waits, or finished its turn after run cut was cut off, so the to-do goes on without cut. A
// finished run does not carry a cut one that answers for a part of its own, and a supervisor Agent's never does.
func carries(o, cut run) bool {
	switch o.kind {
	case runRunning, runPersona, runStarting, runBackground, runWaits, runHeld:
		return true
	case runUnread, runIdle:
		return cut.link.Assignment == nil && o.link.Source != sourceLeader && o.s.TurnError == "" && stopped(*o.s) && o.since().After(cut.since())
	}
	return false
}
