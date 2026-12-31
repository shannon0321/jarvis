package rollover

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

const (
	briefTimeout = 90 * time.Second
	// handoverMost bounds how long what is not the owner's waits for a handoff whose turn never ends.
	handoverMost = 3 * time.Minute
)

// HandingOver reports that session writes its handoff or is being switched. It ends when the next segment takes over,
// or when the handoff failed or was put off for a turn under way.
func (d *Domain) HandingOver(session string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	p := d.pending
	return p != nil && p.PreviousSessionID == session &&
		(p.CuttingOver || p.RetryAt.IsZero() && d.now().Sub(p.RequestedAt) < handoverMost)
}

func quiet(status string) bool { return status == proto.StatusIdle || status == proto.StatusDone }

// ObserveUsage catches a threshold crossing inside a long turn and a full
// session on reconnect. Inventory notifications never count as turns.
func (d *Domain) ObserveUsage(ctx context.Context, machine, main string, rows []proto.Session, window int) {
	for _, row := range rows {
		if row.SessionID != main {
			continue
		}
		target := SessionTargetFromProto(machine, main, row, window)
		sample := crossingUsage(target, 0)
		d.mu.Lock()
		interested := target.NativeContext || sample.Full() || d.pending != nil || d.crossing.Full()
		d.mu.Unlock()
		if !interested {
			return
		}
		current, ok := d.host.MainSession(ctx)
		if !ok || !sameTarget(current, machine, main) || current.NativeIdentity != target.NativeIdentity {
			return
		}
		// The next inventory may already contain a reset counter. Retain
		// the actual crossing, even while the turn is still working.
		now := d.now()
		d.mu.Lock()
		d.observeEpochLocked(current)
		var ready bool
		if p := d.pending; p != nil {
			d.waitForBriefLocked(p, now)
			ready = p.ready(now)
		} else if d.lastHardTriggerAt.IsZero() {
			if sample.Full() {
				d.crossing = sample
			}
			ready = d.crossing.Full()
		}
		d.mu.Unlock()
		if ready && quiet(row.Status) && !target.Busy && quiet(current.Status) && !current.Busy {
			go d.automatic(context.WithoutCancel(ctx), machine, main, false)
		}
		return
	}
}

func (d *Domain) observeEpochLocked(target SessionTarget) {
	// Native observation generations fence token samples. Only a logical
	// segment change supersedes an accepted request for the same conversation.
	changed := d.observedSession != target.SessionID || d.observedEpoch != target.Epoch || d.observedMachine != target.MachineID
	if p := d.pending; p != nil && (p.saving || p.CuttingOver) {
		return
	}
	if changed || d.observedNative != target.NativeIdentity {
		d.observedNative = target.NativeIdentity
		d.crossing = ContextUsage{}
	}
	if changed {
		d.observedSession, d.observedEpoch, d.observedMachine = target.SessionID, target.Epoch, target.MachineID
		d.observedTurns = 0
		d.lastHardTriggerAt, d.putOffAt = time.Time{}, time.Time{}
		d.clearPendingLocked()
	}
}

func (p *PendingRollover) ready(now time.Time) bool {
	return !p.saving && !p.CuttingOver && !now.Before(p.RetryAt) && (!p.RetryAt.IsZero() || p.Auto && (p.Expired || !p.Brief.Empty()))
}

func (d *Domain) automatic(ctx context.Context, machine, session string, countTurn bool) CutoverOutcome {
	target, ok := d.host.MainSession(ctx)
	if !ok || !sameTarget(target, machine, session) {
		return CutoverOutcome{}
	}
	now := d.now()
	d.mu.Lock()
	d.observeEpochLocked(target)
	if p := d.pending; p != nil {
		d.waitForBriefLocked(p, now)
	}
	if countTurn {
		d.observedTurns++
	}
	usage := crossingUsage(target, d.observedTurns)
	// AGY and other native backends can reset usage before the turn-end
	// notification. Retain the crossing for this epoch, never the next one.
	if d.pending == nil && d.lastHardTriggerAt.IsZero() && usage.Full() {
		d.crossing = usage
	}
	if target.Busy || !quiet(target.Status) {
		if p := d.pending; countTurn && p != nil && p.ready(now) && p.RetryAt.IsZero() {
			p.CuttingOver = true
			snap := *p
			d.mu.Unlock()
			d.deferSwitch(ctx, snap)
			return CutoverOutcome{}
		}
		d.mu.Unlock()
		return CutoverOutcome{}
	}
	if p := d.pending; p != nil {
		if !p.ready(now) || p.PreviousSessionID != session || p.MachineID != target.MachineID || p.Epoch != target.Epoch {
			d.mu.Unlock()
			return CutoverOutcome{}
		}
		p.CuttingOver = true
		snap := *p
		snap.NativeIdentity = target.NativeIdentity
		d.mu.Unlock()
		return d.cutOver(ctx, snap)
	}
	if !d.crossing.Full() || !d.lastHardTriggerAt.IsZero() ||
		!countTurn && now.Sub(d.putOffAt) < briefTimeout {
		d.mu.Unlock()
		return CutoverOutcome{}
	}
	usage, d.crossing = d.crossing, ContextUsage{}
	id := newRolloverID()
	d.lastHardTriggerAt = now
	p := &PendingRollover{ID: id, RequestedAt: now, saving: true, sending: true, MachineID: target.MachineID, PreviousSessionID: session, Epoch: target.Epoch, NativeIdentity: target.NativeIdentity, Auto: true,
		ContextPercent: usage.Percent, Reason: fmt.Sprintf("automatic rollover at %d%% (%s)", usage.Percent, usage.Metric)}
	d.pending = p
	d.mu.Unlock()
	err := d.save(ctx, *p)
	d.mu.Lock()
	if d.pending != p {
		d.mu.Unlock()
		return CutoverOutcome{}
	}
	p.saving = false
	if err != nil {
		d.clearPendingLocked()
		d.lastCutoverError = err.Error()
		d.mu.Unlock()
		d.logf("assistant: rollover: reserve %s: %v", id, err)
		return CutoverOutcome{Failed: true, Auto: true, Err: err}
	}
	d.mu.Unlock()

	send, cancel := context.WithTimeout(ctx, briefTimeout)
	defer cancel()
	err = d.host.RequestBrief(send, target, id)
	d.mu.Lock()
	p.sending = false
	if d.pending != p || p.CuttingOver || p.saving || !p.Brief.Empty() {
		d.mu.Unlock()
		return CutoverOutcome{}
	}
	if busy(err) {
		// A definite refusal leaves the crossing due. Only the request
		// that still owns this slot may release its reservation.
		p.saving = true
		d.mu.Unlock()
		if clearErr := d.save(context.WithoutCancel(ctx), PendingRollover{}); clearErr != nil {
			d.logf("assistant: rollover: release refused request %s: %v", id, clearErr)
		}
		d.mu.Lock()
		d.clearPendingLocked()
		d.crossing, d.lastHardTriggerAt, d.putOffAt = usage, time.Time{}, now
		d.mu.Unlock()
		return CutoverOutcome{}
	}
	if err == nil {
		d.waitForBriefLocked(p, d.now())
	}
	d.mu.Unlock()
	if err != nil {
		d.logf("assistant: rollover: brief request failed for %s; using checkpoint", id)
		return d.expireBrief(ctx, id)
	}
	return CutoverOutcome{}
}

// busy reports a refusal for the sake of a turn or a question under way.
func busy(err error) bool {
	var refusal *rpc.Error
	if !errors.As(err, &refusal) || refusal.Code != assistantwire.CodeConversationBusy && refusal.Code != proto.CodeInteractionPending {
		return false
	}
	if len(refusal.Data) == 0 {
		return true
	}
	var receipt struct{ Delivered string }
	return json.Unmarshal(refusal.Data, &receipt) == nil && (receipt.Delivered == "" || receipt.Delivered == "none")
}

// Expiry never interrupts a turn. If work or a question is still live the
// checkpoint stays armed for the next quiet boundary, and takes the brief if it
// comes before that: writing one over a full context can take longer than this wait.
func (d *Domain) expireBrief(ctx context.Context, id string) CutoverOutcome {
	d.mu.Lock()
	p := d.pending
	if p == nil || p.ID != id || p.CuttingOver {
		d.mu.Unlock()
		return CutoverOutcome{}
	}
	p.Expired = true
	machine, session := p.MachineID, p.PreviousSessionID
	d.mu.Unlock()
	return d.automatic(ctx, machine, session, false)
}

func (d *Domain) stopBriefTimerLocked() {
	if d.briefTimer != nil {
		d.briefTimer.Stop()
		d.briefTimer = nil
	}
}

func (d *Domain) clearPendingLocked() {
	d.stopBriefTimerLocked()
	d.pending = nil
}
