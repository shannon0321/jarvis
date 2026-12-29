package peera2a

import (
	"context"
	"net/http"
	"time"

	"github.com/shannon0321/jarvis/server/internal/a2awire"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
)

// The reverse pull-lease binding: an agent behind a firewall opens no port. With a scoped credential holding
// a2a.lease:<its peer id> it pulls the tasks waiting for it, each held by a lease it renews while it works, and
// reports each status change with the artifacts made so far. A lease that runs out puts its task back in the queue
// (a few times, then the task fails); a report under the lease that lapsed is still taken while the task has not
// been pulled again. A task the owner withdraws answers cancel_requested on the agent's next renewal or report.

const (
	defaultLease   = 5 * time.Minute
	minLease       = 30 * time.Second
	maxLease       = time.Hour
	maxPull        = 10
	maxLeaseTries  = 5
	maxReportParts = 32
)

func leaseTTL(seconds int) (time.Duration, error) {
	if seconds == 0 {
		return defaultLease, nil
	}
	ttl := time.Duration(seconds) * time.Second
	if ttl < minLease || ttl > maxLease {
		return 0, badRequest("lease_seconds must be between 30 and 3600")
	}
	return ttl, nil
}

var errLeaseMismatch = newError(http.StatusConflict, CodeLeaseMismatch, "lease_id does not hold this task (it lapsed and was pulled again, or was never this task's)")

// leaseTask is a pulled task as A2A: its id and context, submitted, with the messages Persona sent.
func leaseTask(r managerstore.PeerTask) a2awire.Task {
	return a2awire.Task{ID: r.ID, ContextID: cmpOr(r.ContextID, r.ID),
		Status:  a2awire.TaskStatusSnapshot{State: a2awire.TaskStateSubmitted, Timestamp: r.UpdatedAt.UTC().Format(time.RFC3339)},
		History: messages(r)}
}

// Pull hands the agent of peer id up to req.Max waiting tasks, each under a new lease.
func (d *Domain) Pull(ctx context.Context, peerID string, req a2awire.LeasePullRequest) (a2awire.LeasePullResponse, error) {
	ttl, err := leaseTTL(req.LeaseSeconds)
	if err != nil {
		return a2awire.LeasePullResponse{}, err
	}
	n := req.Max
	if n == 0 {
		n = 1
	}
	if n < 0 || n > maxPull {
		return a2awire.LeasePullResponse{}, badRequest("max must be between 1 and 10")
	}
	st, err := d.store()
	if err != nil {
		return a2awire.LeasePullResponse{}, err
	}
	var now time.Time
	out := a2awire.LeasePullResponse{Leases: []a2awire.LeaseGrant{}}
	var peer managerstore.A2APeer
	var observed bool
	var pulled []managerstore.PeerTask
	err = st.PeerA2ATransaction(ctx, func(tx *managerstore.PeerA2ATx) error {
		p, found, err := tx.Peer(peerID)
		if err != nil {
			return err
		}
		if !found {
			return errPeerUnknown
		}
		if !leased(p.Binding) {
			return badRequest("peer " + peerID + " does not pull its tasks")
		}
		if !p.Enabled {
			return newError(http.StatusConflict, CodePeerDisabled, "the owner disabled peer "+peerID)
		}
		now = d.now()
		until := now.Add(ttl)
		peer = p
		first, err := checkLeaseIdentity(ctx, tx, p)
		if err != nil {
			return err
		}
		if err := tx.RecordPull(p, now, first); err != nil {
			return err
		}
		observed, err = tx.Contact(p, now)
		if err != nil {
			return err
		}
		if first || observed {
			return nil
		}
		tasks, err := tx.LeasableTasks(peerID, p.IdentityGeneration, now, n)
		if err != nil {
			return err
		}
		for _, r := range tasks {
			r.LeaseID, r.LeaseExpiresAt, r.Attempt = "lse_"+d.random(12), &until, r.Attempt+1
			r.State, r.A2AState, r.UpdatedAt, r.NextAttemptAt = StateAccepted, string(a2awire.TaskStateSubmitted), now, nil
			if err := tx.AddEvent(managerstore.PeerTaskEvent{TaskID: r.ID, Source: sourceLeaseReport, State: r.State,
				Summary: "pulled under " + r.LeaseID, At: now}); err != nil {
				return err
			}
			if err := tx.UpdateTask(r); err != nil {
				return err
			}
			pulled = append(pulled, r)
			out.Leases = append(out.Leases, a2awire.LeaseGrant{LeaseID: r.LeaseID, LeaseExpiresAt: until, Task: leaseTask(r),
				SkillHint: r.SkillHint})
		}
		return nil
	})
	if err != nil {
		return a2awire.LeasePullResponse{}, err
	}
	if observed && d.deps.Control.Signal != nil {
		d.deps.Control.Signal()
	}
	for _, r := range pulled {
		d.changed(ctx, r)
		env := d.envelope(r, peer)
		env.At = now
		if err := (auditor{d}).Audit(ctx, auditOf(env, "pulled")); err != nil {
			d.logf("a2a: audit the pull of %s: %v", r.ID, err)
		}
	}
	return out, nil
}

// leasedTask finds a task an agent of peer may act on under leaseID.
func leasedTask(ctx context.Context, tx *managerstore.PeerA2ATx, id string, peer func(string) bool, leaseID string, now time.Time, renew bool) (managerstore.PeerTask, error) {
	r, found, err := tx.Task(id)
	if err != nil {
		return r, err
	}
	if !found || !leased(r.Binding) || !peer(r.PeerID) {
		return r, errNotFound
	}
	p, err := taskPeer(tx, r)
	if err != nil {
		return r, err
	}
	first, err := checkLeaseIdentity(ctx, tx, p)
	if err != nil {
		return r, err
	}
	if first {
		return r, errNotFound
	}
	if leaseID == "" || r.LeaseID != leaseID {
		return r, errLeaseMismatch
	}
	// Pausing lets a worker finish its current lease, never extend it.
	if !p.Enabled && !r.CancelRequested && (renew || r.LeaseExpiresAt == nil || !now.Before(*r.LeaseExpiresAt)) {
		return r, newError(http.StatusConflict, CodePeerDisabled, "the owner disabled peer "+p.ID)
	}
	return r, nil
}

// Renew extends a lease; a task the owner withdrew answers cancel_requested.
func (d *Domain) Renew(ctx context.Context, id string, peer func(string) bool, req a2awire.LeaseRenewRequest) (a2awire.LeaseRenewResponse, error) {
	ttl, err := leaseTTL(req.LeaseSeconds)
	if err != nil {
		return a2awire.LeaseRenewResponse{}, err
	}
	st, err := d.store()
	if err != nil {
		return a2awire.LeaseRenewResponse{}, err
	}
	var out a2awire.LeaseRenewResponse
	err = st.PeerA2ATransaction(ctx, func(tx *managerstore.PeerA2ATx) error {
		now := d.now()
		r, err := leasedTask(ctx, tx, id, peer, req.LeaseID, now, true)
		if err != nil {
			return err
		}
		if r.CancelRequested || r.State == StateCancelled {
			out.CancelRequested = true
			if r.LeaseExpiresAt != nil {
				out.LeaseExpiresAt = *r.LeaseExpiresAt
			}
			return nil
		}
		if r.State != StateAccepted {
			return newError(http.StatusConflict, CodeWrongState, "task "+id+" is "+r.State+": there is no lease to renew")
		}
		until := now.Add(ttl)
		r.LeaseExpiresAt, r.UpdatedAt, out.LeaseExpiresAt = &until, now, until
		return tx.UpdateTask(r)
	})
	return out, err
}

// Report records a leased task's status and artifacts.
func (d *Domain) Report(ctx context.Context, id string, peer func(string) bool, req a2awire.LeaseReportRequest) (a2awire.LeaseReportResponse, error) {
	if !req.Status.State.Known() || req.Status.State == a2awire.TaskStateUnspecified {
		return a2awire.LeaseReportResponse{}, badRequest("status.state must be a TASK_STATE_ value")
	}
	if len(req.Artifacts) > maxReportParts {
		return a2awire.LeaseReportResponse{}, badRequest("a report carries at most 32 artifacts")
	}
	st, err := d.store()
	if err != nil {
		return a2awire.LeaseReportResponse{}, err
	}
	var row managerstore.PeerTask
	out := a2awire.LeaseReportResponse{TaskID: id}
	err = st.PeerA2ATransaction(ctx, func(tx *managerstore.PeerA2ATx) error {
		now := d.now()
		r, err := leasedTask(ctx, tx, id, peer, req.LeaseID, now, false)
		if err != nil {
			return err
		}
		out.CancelRequested = r.CancelRequested
		if Final(r.State) {
			out.State = a2awire.TaskState(r.A2AState)
			if r.State == StateCancelled && req.Status.State == a2awire.TaskStateCanceled {
				return nil // the agent confirms the owner's cancel
			}
			return newError(http.StatusConflict, CodeWrongState, "task "+id+" already ended ("+r.State+")")
		}
		if err := d.applyA2A(tx, &r, req.Status, req.Artifacts, req.Append, sourceLeaseReport, now); err != nil {
			return err
		}
		if r.State != StateAccepted {
			r.LeaseExpiresAt = nil // ended or waits for input: nothing to hold
		}
		row, out.State = r, a2awire.TaskState(r.A2AState)
		return tx.UpdateTask(r)
	})
	if err != nil {
		return out, err
	}
	if row.ID != "" {
		d.changed(ctx, row)
		d.route(ctx, row)
	}
	return out, nil
}

// lapseLeases puts the tasks whose lease ran out back in the queue, or fails them after maxLeaseTries.
func (d *Domain) lapseLeases(ctx context.Context, st Store) {
	lapsed, err := st.PeerTasksLeaseLapsed(ctx, d.now(), sweepBatch)
	if err != nil {
		d.logf("a2a: read the lapsed leases: %v", err)
		return
	}
	for _, l := range lapsed {
		now := d.now()
		var row managerstore.PeerTask
		err := st.PeerA2ATransaction(ctx, func(tx *managerstore.PeerA2ATx) error {
			r, found, err := tx.Task(l.ID)
			if err != nil || !found || r.State != StateAccepted || r.LeaseExpiresAt == nil || r.LeaseExpiresAt.After(now) {
				return err
			}
			if r.Attempt >= maxLeaseTries {
				if err := setState(&r, Report{State: StateFailed, Error: "the agent let its lease run out " + itoa(r.Attempt) + " times"}, now); err != nil {
					return err
				}
				r.LeaseExpiresAt = nil
			} else {
				r.State, r.UpdatedAt, r.A2AState = StatePending, now, string(a2awire.TaskStateSubmitted)
			}
			row = r
			if err := tx.AddEvent(managerstore.PeerTaskEvent{TaskID: r.ID, Source: "persona", State: r.State,
				Error: "lease " + r.LeaseID + " ran out", At: now}); err != nil {
				return err
			}
			return tx.UpdateTask(r)
		})
		if err != nil {
			d.logf("a2a: lapse the lease of %s: %v", l.ID, err)
			continue
		}
		if row.ID != "" {
			d.changed(ctx, row)
			d.route(ctx, row)
		}
	}
}
