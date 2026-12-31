package devices

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/devices/inputdelivery"
	"github.com/shannon0321/jarvis/server/internal/devicewire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

func (d *Devices) hasInteraction(m *Machine, id string) bool {
	row, _ := m.session(id)
	return row.Status == proto.StatusBlocked || row.PendingInteractions > 0 ||
		d.opts.InteractionPending != nil && d.opts.InteractionPending(m.cfg.ID, id)
}

type agentInputRestoreKey struct{}

func (d *Devices) admitAgentInput(ctx context.Context, machine, method string, params json.RawMessage) (context.Context, func(), error) {
	if d.opts.AdmitAgentInput == nil || ctx.Value(agentInputRestoreKey{}) != nil {
		return ctx, nil, nil
	}
	restore, release, err := d.opts.AdmitAgentInput(ctx, machine, method, params)
	if err != nil || release == nil {
		return ctx, nil, err
	}
	return context.WithValue(ctx, agentInputRestoreKey{}, restore), release, nil
}

func (d *Devices) interactionDelivery(ctx context.Context, m *Machine, p devicewire.NodeCall,
	send func(context.Context) (json.RawMessage, error)) (json.RawMessage, error) {
	if p.TimeoutMS > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, time.Duration(p.TimeoutMS)*time.Millisecond)
		defer cancel()
	}
	ctx, release, err := d.admitAgentInput(ctx, m.cfg.ID, p.Method, p.Params)
	if err != nil {
		return nil, rpc.NotSent(err)
	}
	if release != nil {
		defer release()
	}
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
	return d.inputGate.Deliver(ctx, p, draining || devicewire.LogicalInput(ctx), func(id string) bool { return d.hasInteraction(m, id) },
		inputdelivery.Queue{Behind: bind(d.holdBehind), Hold: bind(d.hold)}, func() (json.RawMessage, error) { return send(ctx) })
}

// CancelPendingAgentSends withdraws automated instructions still held behind
// an owner interaction. Never withdraw owner input, another sender's outbox,
// an uncertain delivery or a message a dispatcher has already claimed.
func (d *Devices) CancelPendingAgentSends(ctx context.Context, machine, session string) (int, error) {
	store := d.heldStore()
	if store == nil {
		return 0, nil
	}
	count, err := d.heldQueue().CancelPending(ctx, machine, session,
		func(id string) bool { return strings.HasPrefix(id, "agent-send-") },
		func(ctx context.Context, seq int64) (bool, error) {
			return store.DeleteHeldOperation(ctx, seq, managerstore.HeldWaiting)
		})
	return count, heldError(err)
}
