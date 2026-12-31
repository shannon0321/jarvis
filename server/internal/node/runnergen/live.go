package runnergen

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// The journal is the single commit point. Before it advances, the source
// retains its process and the target has only validated the record. Afterwards
// recovery can only finish the committed transfer, never undo it on a timeout.
func (c *Coordinator) move(ctx context.Context, from, to Runner, id string) error {
	source, target := from.Conn(), to.Conn()
	if source.Drain != Draining || target.Drain != Serving || source.Kind != target.Kind {
		return ErrMoving
	}
	if c.ListedOwner != nil {
		if owner := c.ListedOwner(id); owner != 0 && owner != registration(source) && owner != registration(target) {
			return ErrMoving
		}
	}
	epoch, ok := c.reserve(id, source, target)
	if !ok {
		return ErrMoving
	}
	defer c.Moves.End(id, false)
	record, err := c.snapshot(ctx, from, id, epoch)
	if err != nil {
		return err
	}
	p := &Pending{Kind: source.Kind, From: registration(source), To: registration(target), SourceEpoch: epoch, Epoch: epoch + 1, Record: record}
	// A stale copy can remain on a third runner. Retire it against the
	// existing owner's receipt without installing that copy over a live turn.
	if p.To != 0 && c.Moves.Owner(id) == p.To && !from.Owns(id) {
		p.Epoch = epoch
	}
	if err := c.prepare(ctx, to, id, p); err != nil {
		c.adoptionFailed(id, handoff{Kind: p.Kind, From: p.From, To: p.To}, from, to, err)
		return err
	}
	if err := c.Moves.storeLive(id, p, false); err != nil {
		return err
	}
	return c.transfer(ctx, id, p, from, to)
}

func (c *Coordinator) snapshot(ctx context.Context, from Runner, id string, epoch int64) (json.RawMessage, error) {
	var snapshot struct {
		receipt
		Record json.RawMessage `json:"record"`
	}
	if err := c.call(ctx, from, "runtime.prepare_release", map[string]any{"session_id": id, "epoch": epoch}, &snapshot); err != nil {
		return nil, err
	}
	if snapshot.ID != id || snapshot.Epoch != epoch || len(snapshot.Record) == 0 || string(snapshot.Record) == "null" {
		return nil, fmt.Errorf("invalid release for %s at epoch %d", id, epoch)
	}
	return snapshot.Record, nil
}

type receipt struct {
	ID    string `json:"session_id"`
	Epoch int64  `json:"epoch"`
}

func (c *Coordinator) confirm(ctx context.Context, r Runner, method, id string, epoch int64, record json.RawMessage) error {
	params := map[string]any{"session_id": id, "epoch": epoch}
	if record != nil {
		params["record"] = record
	}
	var got receipt
	if err := c.call(ctx, r, method, params, &got); err != nil {
		return err
	}
	if got.ID != id || got.Epoch != epoch {
		return fmt.Errorf("%s: expected %s at epoch %d, got %s at %d", method, id, epoch, got.ID, got.Epoch)
	}
	return nil
}

func (c *Coordinator) prepare(ctx context.Context, to Runner, id string, p *Pending) error {
	err := c.confirm(ctx, to, "runtime.prepare_adopt", id, p.Epoch, p.Record)
	var refused *rpc.Error
	if errors.As(err, &refused) && refused.Code == codeBusy && c.confirm(ctx, to, "runtime.ownership", id, p.Epoch, nil) == nil {
		return nil
	}
	return err
}

// restore takes a quiet record loaded from State after its committed
// owner exited. A released driver can only write again after adoption.
func (c *Coordinator) restore(ctx context.Context, r Runner, id string, e epoch) (int64, error) {
	conn := r.Conn()
	if conn.Drain != Serving || c.SourceGone == nil || !c.SourceGone(e.Handoff.Kind, e.Handoff.To) {
		return 0, ErrMoving
	}
	n, ok := c.Moves.Begin(id)
	if !ok {
		return 0, ErrMoving
	}
	defer c.Moves.End(id, false)
	if n != e.N || c.Moves.Owner(id) != e.Handoff.To {
		return 0, ErrMoving
	}
	record, err := c.snapshot(ctx, r, id, n)
	if err != nil {
		return 0, err
	}
	p := &Pending{Kind: conn.Kind, From: e.Handoff.To, To: registration(conn), SourceEpoch: n, Epoch: n + 1, Record: record}
	if err := c.prepare(ctx, r, id, p); err != nil {
		return 0, err
	}
	if err := c.Moves.storeLive(id, p, true); err != nil {
		return 0, err
	}
	return p.Epoch, c.transfer(ctx, id, p, nil, r)
}

func (c *Coordinator) transfer(ctx context.Context, id string, p *Pending, from, to Runner) error {
	if from == nil && (c.SourceGone == nil || !c.SourceGone(p.Kind, p.From)) {
		return ErrMoving
	}
	if registration(to.Conn()) != p.To {
		// A disconnect is not a death certificate. Only a verified exit allows
		// another registration to receive the record, at a fresh epoch.
		if c.SourceGone == nil || !c.SourceGone(p.Kind, p.To) {
			return ErrMoving
		}
		next := *p
		next.To = registration(to.Conn())
		if c.Moves.Epoch(id) == p.Epoch {
			next.Epoch++
		}
		if next.From == next.To && from != nil {
			if err := c.confirm(ctx, from, "runtime.seal", id, next.SourceEpoch, next.Record); err != nil {
				return err
			}
		}
		if err := c.prepare(ctx, to, id, &next); err != nil {
			return err
		}
		p = &next
		if err := c.Moves.storeLive(id, p, false); err != nil {
			return err
		}
	}
	if c.Moves.Epoch(id) < p.Epoch || p.SourceEpoch == p.Epoch {
		if from != nil {
			err := c.confirm(ctx, from, "runtime.seal", id, p.SourceEpoch, p.Record)
			if err != nil {
				var refused *rpc.Error
				if errors.As(err, &refused) && refused.Code == codeBusy {
					return errors.Join(err, c.Moves.storeLive(id, nil, false))
				}
				return err
			}
		}
		if err := c.Moves.storeLive(id, p, true); err != nil {
			return err
		}
	}
	if to.Conn().Drain != Serving {
		return ErrMoving
	}
	if err := c.confirm(ctx, to, "runtime.adopt", id, p.Epoch, p.Record); err != nil {
		if reconcile := c.confirm(context.WithoutCancel(ctx), to, "runtime.ownership", id, p.Epoch, nil); reconcile != nil {
			return errors.Join(err, reconcile)
		}
	}
	if to.Conn().Drain != Serving {
		return ErrMoving
	}
	if from != nil && from.Conn().Serial != to.Conn().Serial {
		if err := c.confirm(ctx, from, "runtime.release", id, p.SourceEpoch, p.Record); err != nil {
			return err
		}
		if c.OnMoved != nil {
			c.OnMoved(id, from, to)
		}
	}
	if err := c.Moves.storeLive(id, nil, false); err != nil {
		return err
	}
	c.logf("session %s moved to runner %d (epoch %d)", id, to.Conn().Serial, p.Epoch)
	return nil
}
