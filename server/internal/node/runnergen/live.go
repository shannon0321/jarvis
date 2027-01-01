package runnergen

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

const codeUnsupported = "unsupported"

// The journal is the single commit point. Before it advances, the source
// retains its process and the target has only validated the record. Afterwards
// recovery can only finish the committed transfer, never undo it on a timeout.
func (c *Coordinator) move(ctx context.Context, from, to Runner, id string) error {
	source, target := from.Conn(), to.Conn()
	if source.Drain != Draining || target.Drain != Serving || source.Kind != target.Kind {
		return ErrMoving
	}
	if !supportsOwnershipEpoch(to) {
		return &rpc.Error{Code: codeUnsupported, Message: "target runner does not support ownership_epoch"}
	}
	if c.ListedOwner != nil {
		if owner := c.ListedOwner(id); owner != 0 && owner != registration(source) && owner != registration(target) {
			return ErrMoving
		}
	}
	if !supportsOwnershipEpoch(from) {
		return c.moveLegacy(ctx, from, to, id)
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
		if next.From != next.To {
			if err := c.prepare(ctx, to, id, &next); err != nil {
				return err
			}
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
		if from != nil && p.From == p.To {
			if err := c.prepare(ctx, to, id, p); err != nil {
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

// moveLegacy drains a quiet session off a pre-ownership_epoch predecessor onto an ownership_epoch successor.
// Pre-epoch runners lack runtime.prepare_release/seal and disable idle reaping while draining, so releasing at a
// quiet boundary (which the runner refuses with agent_busy if any turn, command, or open card is active) and
// immediately journaling Pending before adoption lets superseded pre-epoch runners drain cleanly without cutting turns.
func (c *Coordinator) moveLegacy(ctx context.Context, from, to Runner, id string) error {
	source, target := from.Conn(), to.Conn()
	curEpoch, ok := c.reserve(id, source, target)
	if !ok {
		return ErrMoving
	}
	defer c.Moves.End(id, false)
	var released struct {
		ID     string          `json:"session_id"`
		Epoch  int64           `json:"epoch"`
		Record json.RawMessage `json:"record"`
	}
	if err := c.call(ctx, from, "runtime.release", map[string]any{"session_id": id, "epoch": curEpoch}, &released); err != nil {
		var refused *rpc.Error
		if errors.As(err, &refused) && refused.Code == proto.CodeNotFound {
			return nil
		}
		return err
	}
	if (released.ID != "" && released.ID != id) || released.Epoch != curEpoch || len(released.Record) == 0 || string(released.Record) == "null" {
		return fmt.Errorf("invalid legacy release for %s at epoch %d", id, curEpoch)
	}
	pair := handoff{Kind: source.Kind, From: registration(source), To: registration(target)}
	// A stale copy on a pre-epoch runner after the target already owns id: releasing it cleaned up the
	// predecessor without overwriting the target's live state.
	if pair.To != 0 && c.Moves.Owner(id) == pair.To && !from.Owns(id) {
		return nil
	}
	p := &Pending{Kind: pair.Kind, From: pair.From, To: pair.To, Record: released.Record}
	if err := c.Moves.storeLive(id, p, false); err != nil {
		return err
	}
	if to.Conn().Drain != Serving {
		return ErrMoving
	}
	if err := c.adopt(ctx, to, id, curEpoch+1, released.Record); err != nil {
		if c.confirm(context.WithoutCancel(ctx), to, "runtime.ownership", id, curEpoch+1, nil) != nil {
			var refused *rpc.Error
			if errors.As(err, &refused) && refused.Code == codeBusy && to.Owns(id) &&
				c.confirm(context.WithoutCancel(ctx), to, "runtime.writer", id, curEpoch, nil) == nil {
				if saveErr := c.Moves.persist(id, func(next *epoch) {
					next.Pending = nil
					next.assign(curEpoch, pair)
				}); saveErr != nil {
					return saveErr
				}
				if c.OnMoved != nil {
					c.OnMoved(id, from, to)
				}
				return nil
			}
			c.adoptionFailed(id, pair, from, to, err)
			return err
		}
	}
	if c.OnMoved != nil {
		c.OnMoved(id, from, to)
	}
	if err := c.Moves.end(id, true, pair.To); err != nil {
		return err
	}
	c.logf("session %s moved from legacy runner %d to %d (epoch %d)", id, source.Serial, target.Serial, curEpoch+1)
	return nil
}
