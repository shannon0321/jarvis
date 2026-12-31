package rollover

import (
	"context"
	"errors"
	"time"
)

// Main has one automatic request. The revision fences an outgoing Manager's
// late writes when the successor resumes that request.
const attemptKey = "assistant.rollover_attempt"

type AttemptStore interface {
	Setting(context.Context, string, any) (bool, error)
	CompareSetting(context.Context, string, int64, any) (bool, error)
}

type attempt struct {
	Revision int64 `json:"revision"`
	PendingRollover
}

func (d *Domain) restore() {
	if d.store == nil {
		return
	}
	var a struct {
		attempt
		Deferred bool // older Managers saved an immediate retry separately
	}
	if _, err := d.store.Setting(context.Background(), attemptKey, &a); err != nil {
		d.logf("assistant: rollover: read pending request: %v", err)
		return
	}
	if a.Deferred && a.RetryAt.IsZero() {
		a.RetryAt = a.RequestedAt
	}
	d.revision = a.Revision
	d.observedMachine, d.observedSession, d.observedEpoch = a.MachineID, a.PreviousSessionID, a.Epoch
	d.lastHardTriggerAt = a.RequestedAt
	if a.ID != "" {
		d.observedNative, d.pending = a.NativeIdentity, &a.PendingRollover
	}
}

// Only start the timer once the host has observed Main. Construction can
// precede the host's readiness, and a reload does not reset the deadline.
func (d *Domain) waitForBriefLocked(p *PendingRollover, now time.Time) {
	if d.briefTimer != nil || !p.Auto || p.sending || p.saving || p.Expired || !p.Brief.Empty() {
		return
	}
	left := p.RequestedAt.Add(briefTimeout).Sub(now)
	if left <= 0 {
		p.Expired = true
		return
	}
	d.briefTimer = time.AfterFunc(left, func() { d.expireBrief(context.Background(), p.ID) })
}

func (d *Domain) save(ctx context.Context, p PendingRollover) error {
	if d.store == nil {
		return nil
	}
	d.mu.Lock()
	revision := d.revision
	d.mu.Unlock()
	p.CuttingOver = false
	ctx, cancel := context.WithTimeout(ctx, briefTimeout)
	defer cancel()
	won, err := d.store.CompareSetting(ctx, attemptKey, revision, attempt{Revision: revision + 1, PendingRollover: p})
	if err != nil {
		return err
	}
	if !won {
		return errors.New("rollover request superseded")
	}
	d.mu.Lock()
	d.revision++
	d.mu.Unlock()
	return nil
}

// Once staged, the switch owns the brief. Keep just the trigger for this
// segment so a rejected preparation cannot start another handoff turn.
func (d *Domain) finish(ctx context.Context, p PendingRollover) {
	if !p.Auto {
		return
	}
	receipt := PendingRollover{MachineID: p.MachineID, PreviousSessionID: p.PreviousSessionID, Epoch: p.Epoch, RequestedAt: p.RequestedAt}
	if err := d.save(context.WithoutCancel(ctx), receipt); err != nil {
		d.logf("assistant: rollover: release brief %s: %v", p.ID, err)
	}
}
