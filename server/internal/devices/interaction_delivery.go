package devices

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/db"
	"github.com/shannon0321/jarvis/server/internal/devices/inputdelivery"
	"github.com/shannon0321/jarvis/server/internal/devicewire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func (d *Devices) hasInteraction(m *Machine, id string) bool {
	row, _ := m.session(id)
	return row.Status == proto.StatusBlocked || row.PendingInteractions > 0 ||
		d.opts.InteractionPending != nil && d.opts.InteractionPending(m.cfg.ID, id)
}

func (d *Devices) interactionDelivery(ctx context.Context, m *Machine, p devicewire.NodeCall,
	send func() (json.RawMessage, error)) (json.RawMessage, error) {
	_, draining := ctx.Value(heldDeliveryKey{}).(*heldTry)
	p.MachineID = m.cfg.ID
	bind := func(keep func(context.Context, *heldCall) error) func(context.Context, devicewire.NodeCall, string, string) error {
		return func(ctx context.Context, p devicewire.NodeCall, session, id string) error {
			lang := i18n.From(ctx)
			if p.InteractionHold != nil {
				lang = i18n.Lang(p.InteractionHold.Lang)
			}
			return keep(ctx, &heldCall{machine: m.cfg.ID, session: session, id: id, lang: lang,
				hold: true, call: heldEnvelope{NodeCall: p, Interaction: true}})
		}
	}
	return d.inputGate.Deliver(ctx, p, draining, func(id string) bool { return d.hasInteraction(m, id) },
		inputdelivery.Queue{Behind: bind(d.holdBehind), Hold: bind(d.hold)}, send)
}

// CancelPendingAgentSends withdraws automated instructions still held behind
// an owner interaction. Never withdraw owner input, another sender's outbox,
// an uncertain delivery or a message a dispatcher has already claimed.
func (d *Devices) CancelPendingAgentSends(ctx context.Context, machine, session string) (int, error) {
	store := d.heldStore()
	if store == nil {
		return 0, nil
	}
	if !d.heldLoad(ctx) {
		return 0, errHeldStore
	}
	h := &d.held
	h.mu.Lock()
	var pending []*heldRow
	for _, r := range h.rows[machine] {
		if r.SessionID != session || !r.Interaction || r.OwnerInteraction || !strings.HasPrefix(r.OpID, "agent-send-") || r.State != db.HeldWaiting || r.checkFirst() {
			continue
		}
		if r.taken() || r.stale {
			h.mu.Unlock()
			return 0, errHeldSendingNow
		}
		pending = append(pending, r)
	}
	for _, r := range pending {
		r.busy = true
	}
	h.mu.Unlock()
	if len(pending) == 0 {
		return 0, nil
	}
	defer func() {
		h.mu.Lock()
		for _, r := range pending {
			r.busy = false
		}
		h.mu.Unlock()
		d.heldChanged(machine)
		d.heldWake(machine)
	}()
	sctx, cancel := heldStoreCtx(ctx)
	defer cancel()
	for i, r := range pending {
		ok, err := store.DeleteHeldOperation(sctx, r.Seq, db.HeldWaiting)
		if err != nil {
			return i, errHeldStore
		}
		if !ok {
			return i, errHeldSendingNow
		}
		h.mu.Lock()
		h.dropLocked(machine, r.Seq)
		h.mu.Unlock()
	}
	return len(pending), nil
}
