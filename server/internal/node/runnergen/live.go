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
	return c.moveWithBatch(ctx, from, to, id, nil)
}

func (c *Coordinator) moveWithBatch(ctx context.Context, from, to Runner, id string, batch batchLookup) error {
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
		return c.moveLegacy(ctx, from, to, id, batch)
	}
	epoch, tok, ok := c.reserve(id, source, target)
	if !ok {
		return ErrMoving
	}
	defer c.Moves.releaseToken(id, tok)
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
	n, tok, ok := c.Moves.beginToken(id, nil)
	if !ok {
		return 0, ErrMoving
	}
	defer c.Moves.releaseToken(id, tok)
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

// Only a refusal from the source's release RPC describes a native blocker.
// Host admission and target freshness can return the same code.
type legacyReleaseBusy struct {
	error
	epoch int64
}

func (e *legacyReleaseBusy) Unwrap() error { return e.error }

// moveLegacy drains a quiet session off a pre-ownership_epoch predecessor onto an ownership_epoch successor.
// Pre-epoch runners lack runtime.prepare_release/seal and disable idle reaping while draining, so the host fences
// host mutations via Moves.activeCalls/moving, captures target freshness before touching the predecessor, invokes
// legacy runtime.release (which the predecessor refuses with agent_busy if any turn/command/card is active),
// immediately journals a target-fenced Pending record, adopts with freshness checks, and commits durably before OnMoved.
func (c *Coordinator) moveLegacy(ctx context.Context, from, to Runner, id string, batch batchLookup) error {
	source, target := from.Conn(), to.Conn()
	curEpoch, tok, ok, busy := c.reserveLegacy(id, source, target)
	if !ok {
		if busy {
			return &rpc.Error{Code: codeBusy, Message: "the session has a host command in flight"}
		}
		return ErrMoving
	}
	defer c.Moves.releaseToken(id, tok)
	pair := handoff{Kind: source.Kind, From: registration(source), To: registration(target)}
	staleCopy := pair.To != 0 && c.Moves.Owner(id) == pair.To && !from.Owns(id)
	if batch == nil {
		batch = newBatchPeers(ctx)
	}
	var toBatch OfflineRunner
	if !staleCopy {
		var err error
		toBatch, err = batch(to)
		if err != nil {
			return err
		}
	}
	var before *string
	var commitRetained bool
	if !staleCopy && toBatch != nil {
		baseline, err := offlineCall(ctx, toBatch.SnapshotOffline, []OfflineMove{{ID: id, Epoch: curEpoch}})
		if err != nil {
			return err
		}
		switch {
		case baseline[0].Err == nil && baseline[0].Before != nil:
			b := *baseline[0].Before
			before = &b
		case baseline[0].Err != nil && baseline[0].Err.Code == proto.CodeNotFound:
			empty := ""
			before = &empty
		case baseline[0].Err != nil && baseline[0].Err.Code == codeBusy && to.Owns(id) && !from.Owns(id) &&
			c.confirm(ctx, to, "runtime.writer", id, curEpoch, nil) == nil:
			staleCopy = true
			commitRetained = true
		default:
			return baseline[0].Err
		}
	}
	var released struct {
		ID     string          `json:"session_id"`
		Epoch  int64           `json:"epoch"`
		Record json.RawMessage `json:"record"`
	}
	if err := c.call(ctx, from, "runtime.release", map[string]any{"session_id": id, "epoch": curEpoch}, &released); err != nil {
		var refused *rpc.Error
		if !errors.As(err, &refused) {
			return err
		}
		if refused.Code == codeBusy {
			return &legacyReleaseBusy{err, curEpoch}
		}
		if refused.Code == proto.CodeNotFound && c.OnAbsent != nil {
			c.OnAbsent(id, from)
			return nil
		}
		return err
	}
	if (released.ID != "" && released.ID != id) || released.Epoch != curEpoch || len(released.Record) == 0 || string(released.Record) == "null" {
		return fmt.Errorf("invalid legacy release for %s at epoch %d", id, curEpoch)
	}
	if staleCopy {
		if commitRetained {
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
		if c.OnAbsent != nil {
			c.OnAbsent(id, from)
		}
		return nil
	}
	p := &Pending{
		Kind:         pair.Kind,
		From:         pair.From,
		To:           pair.To,
		SourceEpoch:  curEpoch,
		Record:       released.Record,
		Before:       before,
		LegacySource: true,
	}
	if err := c.Moves.storeLive(id, p, false); err != nil {
		// Pre-epoch release already deleted the session in from; try to hand the record back before returning.
		if backErr := c.adopt(context.WithoutCancel(ctx), from, id, curEpoch, released.Record); backErr != nil {
			return errors.Join(err, fmt.Errorf("return released record to legacy runner: %w", backErr))
		}
		return err
	}
	return c.finishLegacyAdoption(ctx, id, curEpoch, p, from, to, toBatch)
}

func (c *Coordinator) observeLegacyTarget(ctx context.Context, id string, curEpoch int64, pair handoff, source, target Runner, toBatch OfflineRunner) (*string, bool, error) {
	baseline, err := offlineCall(ctx, toBatch.SnapshotOffline, []OfflineMove{{ID: id, Epoch: curEpoch}})
	if err != nil {
		return nil, false, err
	}
	switch {
	case baseline[0].Err == nil && baseline[0].Before != nil:
		b := *baseline[0].Before
		return &b, false, nil
	case baseline[0].Err != nil && baseline[0].Err.Code == proto.CodeNotFound:
		empty := ""
		return &empty, false, nil
	case baseline[0].Err != nil && baseline[0].Err.Code == codeBusy && target.Owns(id) &&
		c.confirm(ctx, target, "runtime.writer", id, curEpoch, nil) == nil:
		if saveErr := c.Moves.persist(id, func(next *epoch) {
			next.Pending = nil
			next.assign(curEpoch, pair)
		}); saveErr != nil {
			return nil, false, saveErr
		}
		if c.OnMoved != nil && source != nil && source.Conn().Serial != target.Conn().Serial {
			c.OnMoved(id, source, target)
		}
		return nil, true, nil
	default:
		return nil, false, baseline[0].Err
	}
}

func (c *Coordinator) finishLegacyAdoption(ctx context.Context, id string, curEpoch int64, p *Pending, source, target Runner, toBatch OfflineRunner) error {
	cur := target.Conn()
	if cur.Drain != Serving {
		return ErrMoving
	}
	if !supportsOwnershipEpoch(target) {
		return &rpc.Error{Code: codeUnsupported, Message: "target runner does not support ownership_epoch"}
	}
	pair := handoff{Kind: p.Kind, From: p.From, To: registration(cur)}
	var err error
	var preserved bool
	if toBatch != nil && p.Before != nil {
		var reply []OfflineMove
		reply, err = offlineCall(ctx, toBatch.AdoptOffline, []OfflineMove{{ID: id, Epoch: curEpoch + 1, Record: p.Record, Before: p.Before}})
		if err == nil {
			preserved = reply[0].Preserved
			if reply[0].Err != nil {
				err = reply[0].Err
			}
		}
	} else {
		err = c.adopt(ctx, target, id, curEpoch+1, p.Record)
	}
	if err != nil {
		var refused *rpc.Error
		if errors.As(err, &refused) && refused.Code == codeBusy && target.Owns(id) &&
			c.confirm(context.WithoutCancel(ctx), target, "runtime.writer", id, curEpoch, nil) == nil {
			if saveErr := c.Moves.persist(id, func(next *epoch) {
				next.Pending = nil
				next.assign(curEpoch, pair)
			}); saveErr != nil {
				return saveErr
			}
			if p.LegacySource && c.OnMoved != nil && source != nil && source.Conn().Serial != cur.Serial {
				c.OnMoved(id, source, target)
			}
			return nil
		}
		if adoptionWaiting(id, pair, source, target, err) != nil ||
			c.confirm(context.WithoutCancel(ctx), target, "runtime.ownership", id, curEpoch+1, nil) != nil {
			c.adoptionFailed(id, pair, source, target, err)
			return err
		}
	}
	// Commit durable epoch advancement BEFORE updating host routing (OnMoved/OnAbsent) or releasing the move token.
	if saveErr := c.Moves.commitToken(id, pair.To); saveErr != nil {
		return saveErr
	}
	if p.LegacySource && source != nil && source.Conn().Serial != cur.Serial {
		if preserved {
			if c.OnAbsent != nil {
				c.OnAbsent(id, source)
			}
		} else if c.OnMoved != nil {
			c.OnMoved(id, source, target)
		}
	}
	if source != nil && source.Conn().Serial != cur.Serial {
		c.logf("session %s moved from legacy runner %d to %d (epoch %d)", id, source.Conn().Serial, cur.Serial, curEpoch+1)
	} else {
		c.logf("session %s: its cut move finished on runner %d (epoch %d)", id, cur.Serial, curEpoch+1)
	}
	return nil
}
