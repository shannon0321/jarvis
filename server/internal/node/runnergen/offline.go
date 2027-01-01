package runnergen

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// OfflineMove carries an individual receipt even though its RPC and disk writes are shared with other sessions.
type OfflineMove struct {
	ID        string
	Epoch     int64
	Record    json.RawMessage
	Err       *rpc.Error
	Before    *string
	Preserved bool
}

// OfflineRunner exposes the optional batch protocol. It releases only sessions without a live native process.
type OfflineRunner interface {
	SupportsOfflineBatch(context.Context) bool
	ReleaseOffline(context.Context, []OfflineMove, bool) ([]OfflineMove, error)
	AdoptOffline(context.Context, []OfflineMove) ([]OfflineMove, error)
	SnapshotOffline(context.Context, []OfflineMove) ([]OfflineMove, error)
}

// checkedOfflineRunner distinguishes an RPC error during capability discovery from an authoritative false answer.
type checkedOfflineRunner interface {
	OfflineRunner
	CheckOfflineBatch(context.Context) (bool, error)
}

type batchLookup func(Runner) (OfflineRunner, error)

func newBatchPeers(ctx context.Context) batchLookup {
	peers := make(map[int]OfflineRunner)
	return func(r Runner) (OfflineRunner, error) {
		serial := r.Conn().Serial
		if batch, checked := peers[serial]; checked {
			return batch, nil
		}
		if checked, ok := r.(checkedOfflineRunner); ok {
			probe, cancel := context.WithTimeout(ctx, CallWait)
			supported, err := checked.CheckOfflineBatch(probe)
			cancel()
			if err != nil {
				// Never cache a failed capability RPC as false.
				return nil, err
			}
			if supported {
				peers[serial] = checked
			} else {
				peers[serial] = nil
			}
			return peers[serial], nil
		}
		peers[serial] = nil
		if batch, ok := r.(OfflineRunner); ok {
			probe, cancel := context.WithTimeout(ctx, CallWait)
			supported := batch.SupportsOfflineBatch(probe)
			cancel()
			if supported {
				peers[serial] = batch
			}
		}
		return peers[serial], nil
	}
}

// moveOffline reports progress or a fresh admission on the source. Either clears its retirement timer.
func (c *Coordinator) moveOffline(ctx context.Context, source, target Runner, from, to OfflineRunner, ids []string, previous map[retryKey]retry) (progress bool) {
	src, dst := source.Conn(), target.Conn()
	pair := handoff{Kind: src.Kind, From: registration(src), To: registration(dst)}
	entries := make([]OfflineMove, 0, len(ids))
	legacySource := !supportsOwnershipEpoch(source)
	var working bool
	for _, id := range ids {
		if c.Moves.confirmed(id, pair) && target.Owns(id) {
			continue
		}
		if c.deferred(id, pair, previous, source, target) {
			continue
		}
		var (
			epoch int64
			ok    bool
		)
		if legacySource {
			var busy bool
			epoch, _, ok, busy = c.reserveLegacy(id, src, dst)
			if busy {
				working = true
				continue
			}
		} else {
			epoch, _, ok = c.reserve(id, src, dst)
		}
		if ok {
			entries = append(entries, OfflineMove{ID: id, Epoch: epoch})
		}
	}
	if len(entries) == 0 {
		return working
	}
	var moved, changed []string
	var waits map[string]*adoptionWait
	defer func() {
		if err := c.completeOffline(entries, moved, changed, waits, dst, pair, previous, true); err != nil {
			progress = false
		}
	}()
	reply, err := offlineCall(ctx, func(ctx context.Context, entries []OfflineMove) ([]OfflineMove, error) {
		return from.ReleaseOffline(ctx, entries, false)
	}, entries)
	if err != nil {
		c.batchFailed("release", pair, entries, previous, err)
		return true
	}
	released := reply[:0]
	for _, e := range reply {
		switch {
		case e.Err == nil && len(e.Record) != 0 && string(e.Record) != "null":
			released = append(released, e)
		case e.Err != nil && e.Err.Code == codeBusy:
			working = working || previous[retryKey{id: e.ID, from: pair.From}].tries == 0
			c.failed(e.ID, pair, previous)
		default:
			c.failed(e.ID, pair, previous)
		}
	}
	if len(released) == 0 {
		return working
	}
	sample := make([]OfflineMove, len(released))
	for i, e := range released {
		sample[i] = OfflineMove{ID: e.ID, Epoch: e.Epoch}
	}
	baseline, err := offlineCall(ctx, to.SnapshotOffline, sample)
	if err != nil {
		c.batchFailed("observe successor", pair, released, previous, err)
		return true
	}
	ready := released[:0]
	for i, e := range baseline {
		before := ""
		switch {
		case e.Err == nil && e.Before != nil:
			before = *e.Before
		case e.Err != nil && e.Err.Code == proto.CodeNotFound:
		default:
			c.failed(e.ID, pair, previous)
			continue
		}
		entry := released[i]
		entry.Before = &before
		ready = append(ready, entry)
	}
	released = ready
	if len(released) == 0 {
		return working
	}
	if err := c.Moves.releaseBatch(released, src, pair.To); err != nil {
		c.batchFailed("keep released records", pair, released, previous, err)
		return true
	}
	for i := range released {
		released[i].Epoch++
	}
	moved, changed, waits = c.transferOffline(ctx, source, target, from, to, released, pair, previous)
	return working || len(moved) != 0 || len(changed) != 0
}

func (c *Coordinator) resumeOffline(ctx context.Context, source, target Runner, from, to OfflineRunner, ids []string, unfinished map[string]*Pending, pair handoff, previous map[retryKey]retry) {
	entries := make([]OfflineMove, 0, len(ids))
	for _, id := range ids {
		p := unfinished[id]
		if epoch, ok := c.Moves.begin(id, p); ok {
			entries = append(entries, OfflineMove{ID: id, Epoch: epoch + 1, Record: p.Record, Before: p.Before})
		}
	}
	if len(entries) == 0 {
		return
	}
	moved, changed, waits := c.transferOffline(ctx, source, target, from, to, entries, pair, previous)
	if err := c.completeOffline(entries, moved, changed, waits, target.Conn(), pair, previous, true); err == nil && (len(moved) != 0 || len(changed) != 0) {
		delete(c.wedged, pair.From)
	}
}

// retainedWriter reconciles a command admitted on the target between
// observation and adoption. Keep its actual epoch and native process.
func (c *Coordinator) retainedWriter(ctx context.Context, target Runner, e OfflineMove, pair handoff) bool {
	if e.Err == nil || e.Err.Code != codeBusy || !target.Owns(e.ID) {
		return false
	}
	if err := c.confirm(ctx, target, "runtime.writer", e.ID, e.Epoch-1, nil); err != nil {
		return false
	}
	return c.Moves.persist(e.ID, func(next *epoch) {
		next.Pending = nil
		next.assign(e.Epoch-1, pair)
	}) == nil
}

func (c *Coordinator) transferOffline(ctx context.Context, source, target Runner, from, to OfflineRunner, entries []OfflineMove, pair handoff, previous map[retryKey]retry) (moved, changed []string, waits map[string]*adoptionWait) {
	released, changed, err := c.commitOffline(ctx, source, target, from, entries, pair)
	if err != nil && (source != nil || !errors.Is(err, ErrMoving)) {
		c.batchFailed("finish release", pair, entries, previous, err)
	}
	if len(released) == 0 {
		return nil, changed, nil
	}
	reply, err := offlineCall(ctx, to.AdoptOffline, released)
	if err != nil {
		// The reply can be lost after the commit. Keep the journal and reconcile on the target at the same epoch.
		c.batchFailed("adopt", pair, released, previous, err)
		return nil, changed, nil
	}
	for _, e := range reply {
		if c.retainedWriter(ctx, target, e, pair) {
			changed = append(changed, e.ID)
		} else if e.Err == nil {
			moved = append(moved, e.ID)
		} else {
			if waits == nil {
				waits = make(map[string]*adoptionWait)
			}
			waits[e.ID] = adoptionWaiting(e.ID, pair, source, target, e.Err)
			c.failed(e.ID, pair, previous)
		}
	}
	if len(moved) != 0 {
		if c.OnBatchMoved != nil && source != nil && source.Conn().Serial != target.Conn().Serial {
			c.OnBatchMoved(moved, source, target)
		}
		c.logf("runner %d: adopted %d offline sessions", target.Conn().Serial, len(moved))
	}
	return moved, changed, waits
}

func (c *Coordinator) commitOffline(ctx context.Context, source, target Runner, from OfflineRunner, entries []OfflineMove, pair handoff) (released []OfflineMove, changed []string, err error) {
	if source == nil {
		if c.SourceGone != nil && c.SourceGone(pair.Kind, pair.From) {
			return entries, nil, nil
		}
		return nil, nil, ErrMoving
	}
	if source.Conn().Serial == target.Conn().Serial {
		return entries, nil, nil
	}
	if from == nil {
		return nil, nil, ErrMoving
	}
	confirm := make([]OfflineMove, len(entries))
	for i, e := range entries {
		confirm[i] = OfflineMove{ID: e.ID, Epoch: e.Epoch, Record: e.Record}
	}
	reply, err := offlineCall(ctx, func(ctx context.Context, batch []OfflineMove) ([]OfflineMove, error) {
		return from.ReleaseOffline(ctx, batch, true)
	}, confirm)
	if err != nil {
		return nil, nil, err
	}
	var failed error
	for i, e := range reply {
		switch {
		case e.Err == nil || e.Err.Code == proto.CodeNotFound:
			// Releasing an old inventory copy must not advance the epoch
			// of a third runner that is still serving this session.
			if c.Moves.Owner(e.ID) == pair.To && pair.To != 0 {
				changed = append(changed, e.ID)
				continue
			}
			if c.ListedOwner != nil {
				if owner := c.ListedOwner(e.ID); owner != 0 && owner != pair.From && owner != pair.To {
					changed = append(changed, e.ID)
					continue
				}
			}
			released = append(released, entries[i])
		case e.Err.Code == codeBusy:
			changed = append(changed, e.ID)
		default:
			failed = e.Err
		}
	}
	return released, changed, failed
}

func (c *Coordinator) completeOffline(entries []OfflineMove, moved, changed []string, waits map[string]*adoptionWait, target Conn, pair handoff, previous map[retryKey]retry, recordRetry bool) error {
	err := c.Moves.ApplyBatch(entries, moved, changed, waits, registration(target))
	if err == nil {
		return nil
	}
	c.logf("keep the epochs of %d offline sessions: %v", len(moved), err)
	if recordRetry {
		recorded := make(map[string]bool, len(moved)+len(changed)+len(waits))
		mark := func(id string) {
			if !recorded[id] {
				recorded[id] = true
				c.failed(id, pair, previous)
			}
		}
		for _, id := range moved {
			mark(id)
		}
		for _, id := range changed {
			mark(id)
		}
		for id := range waits {
			mark(id)
		}
		if len(recorded) == 0 {
			for _, e := range entries {
				mark(e.ID)
			}
		}
	}
	return err
}

func (c *Coordinator) batchFailed(action string, pair handoff, entries []OfflineMove, previous map[retryKey]retry, err error) {
	c.logf("runner handoff (%s): %s %d offline sessions: %v", pair.Kind, action, len(entries), err)
	for _, e := range entries {
		c.failed(e.ID, pair, previous)
	}
}

func offlineCall(ctx context.Context, call func(context.Context, []OfflineMove) ([]OfflineMove, error), entries []OfflineMove) ([]OfflineMove, error) {
	ctx, cancel := context.WithTimeout(ctx, CallWait)
	defer cancel()
	reply, err := call(ctx, entries)
	if err != nil {
		return nil, err
	}
	if len(reply) != len(entries) {
		return nil, errors.New("incomplete offline handover reply")
	}
	for i, e := range reply {
		if e.ID != entries[i].ID || e.Epoch != entries[i].Epoch {
			return nil, fmt.Errorf("offline handover reply does not match entry %d", i)
		}
	}
	return reply, nil
}
