package rollover

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

const briefTimeout = 90 * time.Second

func quiet(status string) bool { return status == proto.StatusIdle || status == proto.StatusDone }

// ObserveUsage catches a threshold crossing inside a long turn and a full
// session on reconnect. Inventory notifications never count as turns.
func (d *Domain) ObserveUsage(ctx context.Context, machine, main string, rows []proto.Session, window int) {
	for _, row := range rows {
		if row.SessionID != main {
			continue
		}
		target := SessionTargetFromProto(machine, main, row, window)
		if target.NativeContext {
			current, ok := d.host.MainSession(ctx)
			if !ok || !sameTarget(current, machine, main) || current.NativeIdentity != target.NativeIdentity {
				return
			}
			d.mu.Lock()
			d.observeEpochLocked(current)
			d.mu.Unlock()
		}
		d.mu.Lock()
		pending := d.pending
		ready := pending != nil && pending.Auto && pending.PreviousSessionID == main && !pending.CuttingOver && (pending.Expired || !pending.Brief.Empty())
		crossed := d.crossing.Full() && d.observedSession == main && d.observedMachine == machine
		d.mu.Unlock()
		if ready || crossed {
			if !quiet(row.Status) || target.Busy {
				return
			}
		} else {
			sample := crossingUsage(target, 0)
			if pending != nil || !sample.Full() {
				return
			}
			// A later inventory can already contain a reset counter by the
			// time the async idle check runs. Pin the actual crossing now.
			current, ok := d.host.MainSession(ctx)
			if !ok || !sameTarget(current, machine, main) || current.NativeIdentity != target.NativeIdentity {
				return
			}
			d.mu.Lock()
			d.observeEpochLocked(current)
			if d.pending == nil {
				d.crossing = sample
			}
			d.mu.Unlock()
			if !quiet(current.Status) || current.Busy {
				return
			}
		}
		go d.automatic(context.WithoutCancel(ctx), machine, main, false)
		return
	}
}

func (d *Domain) observeEpochLocked(target SessionTarget) {
	if d.observedSession != target.SessionID || d.observedEpoch != target.Epoch || d.observedMachine != target.MachineID ||
		d.observedNative != target.NativeIdentity {
		d.observedSession, d.observedEpoch, d.observedMachine = target.SessionID, target.Epoch, target.MachineID
		d.observedNative = target.NativeIdentity
		d.observedTurns = 0
		d.crossing = ContextUsage{}
		d.lastHardTriggerAt = time.Time{}
		if d.pending != nil && d.pending.Auto && !d.pending.CuttingOver {
			d.clearPendingLocked()
		}
	}
}

func (d *Domain) automatic(ctx context.Context, machine, session string, countTurn bool) CutoverOutcome {
	target, ok := d.host.MainSession(ctx)
	if !ok || !sameTarget(target, machine, session) {
		return CutoverOutcome{}
	}
	now := d.now()
	d.mu.Lock()
	d.observeEpochLocked(target)
	if countTurn {
		d.observedTurns++
	}
	usage := crossingUsage(target, d.observedTurns)
	// AGY and other native backends can reset usage before the turn-end
	// notification. Retain the crossing for this epoch, never the next one.
	if d.pending == nil && usage.Full() {
		d.crossing = usage
	}
	if target.Busy || !quiet(target.Status) {
		d.mu.Unlock()
		return CutoverOutcome{}
	}
	if p := d.pending; p != nil {
		if !p.Auto || p.CuttingOver || p.PreviousSessionID != session || p.MachineID != target.MachineID || (!p.Expired && p.Brief.Empty()) {
			d.mu.Unlock()
			return CutoverOutcome{}
		}
		p.CuttingOver = true
		snap := *p
		d.mu.Unlock()
		return d.cutOver(ctx, snap)
	}
	if !d.crossing.Full() || !d.lastHardTriggerAt.IsZero() && now.Sub(d.lastHardTriggerAt) < cooldown ||
		!countTurn && now.Sub(d.putOffAt) < briefTimeout {
		d.mu.Unlock()
		return CutoverOutcome{}
	}
	usage, d.crossing = d.crossing, ContextUsage{}
	id := newRolloverID()
	d.lastHardTriggerAt = now
	d.pending = &PendingRollover{ID: id, MachineID: target.MachineID, PreviousSessionID: session, Epoch: target.Epoch, NativeIdentity: target.NativeIdentity, Auto: true,
		ContextPercent: usage.Percent, Reason: fmt.Sprintf("automatic rollover at %d%% (%s)", usage.Percent, usage.Metric)}
	d.briefTimer = time.AfterFunc(briefTimeout, func() { d.expireBrief(context.Background(), id) })
	d.mu.Unlock()

	send, cancel := context.WithTimeout(ctx, briefTimeout)
	defer cancel()
	err := d.host.RequestBrief(send, target, id)
	if busy(err) {
		// A turn has begun that the list does not show yet. A switch now would freeze the conversation under it, with its
		// tools refused and its words lost. The handover is due again at its end, or by the list after a while.
		d.mu.Lock()
		if d.pending != nil && d.pending.ID == id {
			d.clearPendingLocked()
			d.crossing, d.lastHardTriggerAt, d.putOffAt = usage, time.Time{}, now
		}
		d.mu.Unlock()
		return CutoverOutcome{}
	}
	if err != nil {
		d.logf("assistant: rollover: brief request failed for %s; using checkpoint", id)
		return d.expireBrief(ctx, id)
	}
	return CutoverOutcome{}
}

// busy reports a refusal for the sake of a turn or a question under way.
func busy(err error) bool {
	var refusal *rpc.Error
	return errors.As(err, &refusal) && refusal.Code == assistantwire.CodeConversationBusy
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

func (d *Domain) clearPendingLocked() {
	if d.briefTimer != nil {
		d.briefTimer.Stop()
		d.briefTimer = nil
	}
	d.pending = nil
}
