package supervision

import (
	"errors"
	"slices"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/todorecord"
)

// ReviewAdmission holds the current authority and closeout state after the
// Manager authenticates the reviewer and takes the task's review lock. Closes: this acceptance of a supervisor Agent's
// closes the task itself (taskleader.Acceptance).
type ReviewAdmission struct {
	Task, Verdict, Reviewer        string
	Final, Hub, OpenLedger, Closes bool
	PendingCloseout                *TaskReview
}

// AdmitReview returns the delegated closeout disposition and, for a repeated
// submission by its reviewer, the original open-task acknowledgement.
func AdmitReview(a ReviewAdmission) (submit bool, acknowledgement string, err error) {
	if a.Final {
		return false, "", nil
	}
	if a.Verdict == "cancelled" {
		return false, "", errors.New("only Main can close a task; report the reason to Main")
	}
	submit = a.Verdict == "accepted"
	if submit && !a.OpenLedger {
		return false, "", errors.New("verification needs an open supervised task")
	}
	if a.PendingCloseout != nil {
		if submit && !a.Hub && a.PendingCloseout.Reviewer == a.Reviewer {
			return false, prompts.RenderTaskReviewCloseout(prompts.TaskReviewCloseout{ID: a.Task, Again: true}), nil
		}
		return false, "", errors.New("review already submitted; Main must decide whether to accept or request rework")
	}
	return submit && !a.Closes, "", nil
}

// ReviewState is the part of the ledger changed by a review. The Manager writes
// it with the task's criteria and delivery receipts in its existing transaction.
type ReviewState struct {
	State, CheckNote, Supervisor string
	NextCheckAt                  *time.Time
	Round, StalledRounds         int
	Reviews                      []TaskReview
	Control                      Control
}

type ReviewEffect struct {
	Verdict, Note, By, Reviewer string
	Checks                      []assistantwire.ReviewCheck
	Covered                     Coverage
	Receipts                    []DeliveryReceipt
	Revision, SpecRevision      int
	ReworkKind                  string
	Park                        *ReviewPark
	CloseoutPR                  string
	AlsoDone                    []string
}

type ReviewPark struct {
	At     time.Time
	Reason string
	On     string
	After  []string
	Gate   todorecord.Gate
	Agents []proto.Session
}

func (p ReviewPark) Running() bool {
	return p.On == "date" && CountLive(p.Agents) > 0
}

// ApplyReview commits the ledger transition and marks the delivery receipts
// it rules on. A date-only check with a live worker leaves the review open.
func (d *Domain) ApplyReview(v *ReviewState, e ReviewEffect) time.Time {
	at := d.now().UTC()
	r := TaskReview{At: at, Verdict: e.Verdict, Checks: e.Checks, Note: e.Note, By: e.By, Reviewer: e.Reviewer, WorkerTurn: e.Covered.Turn}
	v.Control.Cover(e.Covered, e.Verdict, at)
	if e.Verdict == "rework" {
		r.Round, r.StalledReworkRounds = ApplyReworkAccounting(v.Reviews, &v.Round, &v.StalledRounds, e.ReworkKind)
		r.ReworkKind = e.ReworkKind
	}
	if e.Park != nil {
		p := e.Park
		r.Reason, r.Until, r.WaitingOn, r.After = p.Reason, p.At, p.On, slices.Clone(p.After)
		if p.Gate.Named() {
			gate := p.Gate
			r.Gate = &gate
		}
		v.NextCheckAt, v.CheckNote = &p.At, p.Reason
		v.Control.ResetLiveness(p.Agents, at)
		if p.Running() {
			v.State = Unparked(v.State, v.Round)
			v.Control.MarkProcessed(v.Supervisor, e.Revision, e.Receipts)
			return at
		}
	}
	if e.Verdict == MainCloseout {
		v.Control.Closeout = NewCloseout(v.Supervisor, e.SpecRevision, e.CloseoutPR, e.AlsoDone)
		v.NextCheckAt, v.CheckNote = nil, ""
	}
	v.State = e.Verdict
	v.Control.MarkProcessed(v.Supervisor, e.Revision, e.Receipts)
	v.Reviews = append(v.Reviews, r)
	if len(v.Reviews) > 20 {
		v.Reviews = v.Reviews[len(v.Reviews)-20:]
	}
	return at
}

// ReviewParkError refuses a wait on an open question. Main's wait on predecessor to-dos (after)
// pauses an open question instead: the fix it waits for answers it, and that fix's completion wakes the task
// (WakeAfterPredecessors).
func ReviewParkError(task, question string, supervisor bool, after []string) error {
	if question != "" && (supervisor || len(after) == 0) {
		return WaitRefused(task, question, supervisor)
	}
	return nil
}
