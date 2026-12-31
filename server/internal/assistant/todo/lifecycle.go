package todo

import (
	"slices"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/todo/projection"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/todorecord"
)

// A to-do is open or closed, and an open one's ledger is at one position: working (rework is working after a round),
// parked, waiting for its supervisor's review or for Main's closeout. Accepted and cancelled are ways to be closed.
// Close and Reopen are the only two steps between them; the store writes what they leave in the transaction that closes
// or reopens the row, and Edit.ApplyRow does the same to the copy in memory.

// Close ends v with its to-do, closed by by (done_by) at at: its verdict is all that is left of where it stood.
func (v *Supervision) Close(by string, at time.Time) {
	state := ""
	switch by {
	case managerstore.DoneByReview:
		state = ReviewAccepted
	case managerstore.DoneByCancelled:
		state = ReviewCancelled
	}
	v.settle(state, at)
}

// Reopen starts v's work again at at: no park, review, check or hold from before the close comes back.
func (v *Supervision) Reopen(at time.Time) { v.settle(todorecord.ResumedState(v.Round), at) }

func (v *Supervision) settle(state string, at time.Time) {
	if park := v.Parking(); park != nil {
		park.ParkEndedAt = at.UTC()
	}
	v.State, v.Parked, v.PendingSince = state, nil, nil
	v.NextCheckAt, v.CheckNote, v.Escalation = nil, "", nil
	v.Control.Closeout, v.Control.Execution, v.Control.Liveness, v.Control.Reported = nil, nil, nil, nil
	v.Control.Inputs = nil
}

// ControlPhaseFor is where to-do t's supervision stands: its stage (projection.StageOf), by the holds of the ledger and of
// its Agents.
func (v *Supervision) ControlPhaseFor(t Todo) string {
	switch projection.StageOf(projection.Standing{Closed: t.DoneAt != nil, StartFailed: t.FailedStart(), Asks: v.WaitsOnPeople(t),
		Waits: v.Parking() != nil || t.Holds.Outside, Review: v.State == ReviewPending || v.State == MainCloseout}) {
	case projection.StageClosed:
		return todorecord.Done
	case projection.StageStartFailed, projection.StageAsks:
		return todorecord.WaitingHuman
	case projection.StageWaits:
		return todorecord.WaitingExternal
	case projection.StageReview:
		return todorecord.ReadyForReview
	}
	return todorecord.Running
}

// ReworkedAfter reports whether work was sent back after at: what was reported done by then is not done.
func (v *Supervision) ReworkedAfter(at time.Time) bool {
	return slices.ContainsFunc(v.Reviews, func(r todorecord.TaskReview) bool { return r.Verdict == ReviewRework && r.At.After(at) })
}

// FinishedBy is worker machine/session's done report when its exit ends finished work rather than losing a run: the
// report was made on this assignment, no rework came after it, and the worker began no turn since (row: its session as
// listed, zero when its computer does not list it).
func (t Todo) FinishedBy(machine, session string, row proto.Session) (todorecord.DoneReport, bool) {
	if t.Supervision == nil {
		return todorecord.DoneReport{}, false
	}
	r, ok := t.Supervision.Control.Reported[machine+"/"+session]
	switch {
	case !ok || !r.ResumedAt.IsZero() || !t.HeldBy(machine, session, r.At),
		t.Supervision.ReworkedAfter(r.At),
		row.Facets != nil && row.Facets.Turn != nil && row.Facets.Turn.StartedAt.After(r.At):
		return todorecord.DoneReport{}, false
	}
	return r, true
}

// ReviewState is where t's supervision stands: its position while t is open, its verdict once closed; "" for none.
func (t Todo) ReviewState() string {
	if t.Supervision == nil {
		return ""
	}
	return t.Supervision.State
}

// normalize reads a ledger of an older build as Close and Reopen would have left it: those builds kept the old position
// of a closed or reopened to-do. It reports whether the state was one only they stored, which its supervisor hears of.
func (t *Todo) normalize() (legacy bool) {
	v := t.Supervision
	if v == nil {
		return false
	}
	state, legacy := todorecord.LegacyState(v.State, t.DoneAt != nil)
	switch {
	case t.DoneAt != nil:
		if state != ReviewAccepted && state != ReviewCancelled {
			state = ""
		}
		v.settle(state, *t.DoneAt)
	case state == ReviewAccepted, state == ReviewCancelled, state == ReviewParked && v.Parking() == nil,
		state == MainCloseout && !t.AwaitingMain():
		v.Reopen(v.UpdatedAt)
	case legacy:
		since := v.UpdatedAt
		v.State, v.PendingSince = state, &since
	}
	return legacy && t.DoneAt == nil
}

// LoadLedger gives t its stored ledger, and reports whether its supervisor has to look at it again (normalize).
func (t *Todo) LoadLedger(v *Supervision) bool {
	t.Supervision = v
	return t.normalize()
}
