package todo

import (
	"cmp"
	"slices"
	"time"

	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
)

// RowChange is what publishing a row changed; Before is the to-do as it stood.
type RowChange struct {
	Before            Todo
	Current           Todo
	Released          [][2]string
	SupervisorChanged bool
	Reopened          *Reopening
}

// Reopening describes the close that the reopened row replaced.
type Reopening struct {
	DoneBy        string
	ClosedByJudge bool
	ClosedFor     time.Duration
	WasFinished   bool
}

// ApplyRow publishes a committed row and updates membership in the same generation. A row that closes or reopens the
// to-do ends or restarts its ledger with it, as the store wrote it.
func (w Edit) ApplyRow(id string, row managerstore.TodoRow) (RowChange, bool) {
	t, exists := w.Find(id)
	if !exists {
		return RowChange{}, false
	}
	change := RowChange{Before: Snapshot(t)}
	t.Title = row.Title
	t.Notes = row.Notes
	if row.SpecUpdate != nil && t.Supervision != nil {
		t.Supervision.SpecRev, t.Supervision.SpecUpdatedAt = row.SpecUpdate.Revision, &row.SpecUpdate.At
		t.Supervision.CheckCloseoutSpec()
	}
	becameDone := t.DoneAt == nil && row.DoneAt != nil
	reopened := row.DoneAt == nil && row.StartError == "" && (t.DoneAt != nil || t.StartError != "")
	if reopened {
		change.Reopened = reopeningOf(t, row)
	}
	t.DoneAt = row.DoneAt
	t.StartError, t.StartFailedAt = row.StartError, row.StartFailedAt
	t.DoneBy, t.DoneReason, t.ReopenedAt = row.DoneBy, row.DoneReason, row.ReopenedAt
	if v := t.Supervision; v != nil && becameDone {
		v.Close(row.DoneBy, *row.DoneAt)
	} else if v != nil && reopened {
		v.Reopen(row.UpdatedAt)
	}
	if reopened {
		t.Check = nil // the work it judged is over (task_check.go)
	}
	t.SetPlan(row)
	t.UpdatedAt = row.UpdatedAt
	for _, a := range t.Agents {
		if a.ReleasedAt == nil && a.DismissedAt == nil {
			key := [2]string{a.MachineID, a.SessionID}
			if t.DoneAt != nil || t.StartError != "" {
				if becameDone && w.ActiveOwner(key) == t.ID {
					change.Released = append(change.Released, key) // its pending wake and work card are withdrawn with the todo
				}
				w.DeactivateAgent(key)
			} else {
				w.ActivateAgent(key, t.ID)
			}
		}
	}
	_, hasSupervisor := t.SupervisorAgent()
	change.SupervisorChanged = hasSupervisor && (becameDone || reopened)
	change.Current = Snapshot(t)
	return change, true
}

func reopeningOf(t *Todo, row managerstore.TodoRow) *Reopening {
	at := row.UpdatedAt
	if row.ReopenedAt != nil {
		at = *row.ReopenedAt
	}
	if t.DoneAt == nil { // a failed start, started again
		return &Reopening{ClosedFor: at.Sub(cmp.Or(t.StartFailedAt, &t.UpdatedAt).UTC())}
	}
	return &Reopening{DoneBy: t.DoneBy, ClosedByJudge: closedByJudge(t), ClosedFor: at.Sub(*t.DoneAt), WasFinished: !t.Cancelled()}
}

// closedByJudge: done to-do t was closed by the hub's done judge, not by a person: on its own (done_by auto), or a
// supervised task whose check passed before #5732, which the judge accepted for its supervisor (its review by "judge").
func closedByJudge(t *Todo) bool {
	switch {
	case t.DoneBy == managerstore.DoneByAuto:
		return true
	case t.DoneBy == managerstore.DoneByReview && t.Supervision != nil:
		for _, r := range slices.Backward(t.Supervision.Reviews) {
			if r.Verdict == ReviewAccepted {
				return r.By == "judge"
			}
		}
	}
	return false
}

// InsertRow publishes a new durable Todo and both endpoints of its related links.
func (w Edit) InsertRow(row managerstore.TodoRow) Todo {
	id := row.ID
	images, imageData := ImageMetadata(id, row.Images)
	tObj := &Todo{ID: id, Title: row.Title, Notes: row.Notes, CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt, Origin: row.Origin,
		PlanID: row.PlanID, Quiet: row.Quiet, Spaces: make([]TodoSpace, 0), Agents: make([]TodoAgent, 0), Images: images, ImageData: imageData}
	tObj.SetPlan(row)
	w.Put(id, tObj)
	w.ReplaceRelated(id, row.RelatedIDs)
	return Snapshot(tObj)
}

// Retire clears links after durable deletion. The caller records removal evidence
// before deleting the row while still holding the publication lease.
func (w Edit) Retire(id string) (*Todo, bool) {
	if cur, ok := w.Find(id); ok {
		_, hasLeader := cur.SupervisorAgent()
		hadSupervisor := cur.DoneAt == nil && hasLeader
		if cur.RequireAcceptedAfter {
			w.MarkDeletedRequestGate(id)
		}
		for _, a := range cur.Agents {
			if a.ReleasedAt == nil && a.DismissedAt == nil {
				w.DeactivateAgent([2]string{a.MachineID, a.SessionID})
			}
		}
		for _, sp := range cur.Spaces {
			w.UnbindWorkspace(sp.MachineID + "/" + sp.Space)
		}
		w.ReplaceRelated(id, nil)
		return cur, hadSupervisor
	}
	return nil, false
}

// RecordStartFailure keeps why and when open to-do id's agent did not start, and retires its current worker links.
func (w Edit) RecordStartFailure(id, reason string, at time.Time) [][2]string {
	t := w.Item(id)
	t.StartError, t.StartFailedAt = reason, &at
	t.UpdatedAt = at
	var failKeys [][2]string
	for _, a := range t.Agents {
		key := [2]string{a.MachineID, a.SessionID}
		if w.ActiveOwner(key) == id {
			failKeys = append(failKeys, key) // its pending wake and work card are withdrawn with the todo
			w.DeactivateAgent(key)
		}
	}
	return failKeys
}
