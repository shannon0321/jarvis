package harness

import (
	"bytes"
	"context"
	"encoding/json"
	"slices"
	"strings"
	"sync"

	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// Ownership belongs to the driver, not a host connection. An admitted
// mutation excludes a seal until it returns, including across a lost reply.
// No mutex is held while calling the driver or waiting for a native process.
type Ownership struct {
	mu         sync.Mutex
	sessions   map[string]*lease
	legacy     bool
	roleChange bool
	transfers  int
}

type lease struct {
	epoch    int64
	active   int
	changing bool
	phase    leasePhase
	seal     string
}

type leasePhase uint8

const (
	unbound leasePhase = iota
	serving
	adopted
	sealed
	released
)

func (o *Ownership) Fences() *Ownership { return o }

func (o *Ownership) session(id string) *lease {
	if o.sessions == nil {
		o.sessions = make(map[string]*lease)
	}
	if o.sessions[id] == nil {
		o.sessions[id] = &lease{}
	}
	return o.sessions[id]
}

func staleEpoch() error { return &rpc.Error{Code: "stale_epoch"} }

// Hello negotiates versioned native admission in both directions. A
// pre-epoch host sends no stamp even after adopting a nonzero epoch.
func (o *Ownership) Hello(ctx context.Context, peer *rpc.Peer, params map[string]any) error {
	params["ownership_epoch"] = true
	var reply struct {
		Features []string `json:"features"`
	}
	if err := peer.Call(ctx, "runtime.hello", params, &reply); err != nil {
		return err
	}
	o.mu.Lock()
	o.legacy = !slices.Contains(reply.Features, "ownership_epoch")
	o.mu.Unlock()
	return nil
}

// MutationID names the public session used by a command. Resume references
// have meaning only on the launch path.
func MutationID(method, id, resume string) string {
	if (method == "session.start" || method == "session.resume") && resume != "" {
		return resume
	}
	return id
}

// Admit pins the writer until a native call returns. A restored process
// learns its epoch from the host's first versioned request.
func (o *Ownership) Admit(id string, stamp *int64) (func(), error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	l := o.session(id)
	epoch := int64(0)
	if stamp != nil {
		epoch = *stamp
	} else if o.legacy {
		epoch = l.epoch
	}
	if l.phase == unbound && !l.changing && epoch >= 0 {
		l.epoch, l.phase = epoch, serving
	}
	if l.phase >= sealed || l.changing || epoch != l.epoch || epoch < 0 {
		return nil, staleEpoch()
	}
	l.active++
	return func() { o.mu.Lock(); l.active--; o.mu.Unlock() }, nil
}

// changeRole and generation operations exclude one another even when
// an earlier host timed out with an RPC still running.
func (o *Ownership) changeRole(g Generation, on bool) (any, error) {
	o.mu.Lock()
	if o.roleChange || o.transfers != 0 {
		o.mu.Unlock()
		return nil, ErrBusy
	}
	o.roleChange = true
	o.mu.Unlock()
	defer func() { o.mu.Lock(); o.roleChange = false; o.mu.Unlock() }()
	g.Drain(on)
	held, _ := g.Held()
	return map[string]any{"held": held}, nil
}

func (o *Ownership) reserveRole(g Generation, method string) (func(), error) {
	o.mu.Lock()
	if o.roleChange {
		o.mu.Unlock()
		return nil, ErrBusy
	}
	o.transfers++
	o.mu.Unlock()
	done := func() { o.mu.Lock(); o.transfers--; o.mu.Unlock() }
	_, draining := g.Held()
	switch method {
	case "runtime.release", "runtime.release_batch":
		if !draining {
			done()
			return nil, &rpc.Error{Code: "generation_state"}
		}
	case "runtime.adopt", "runtime.prepare_adopt", "runtime.adopt_batch", "runtime.offline_records":
		if draining {
			done()
			return nil, &rpc.Error{Code: "generation_state"}
		}
	}
	return done, nil
}

// transition serializes one generation operation with native admission.
// A released lease remains fenced through drain changes and stale inventory.
func (o *Ownership) transition(g Generation, method, id string, epoch int64, record json.RawMessage) (any, error) {
	o.mu.Lock()
	l := o.session(id)
	reply := map[string]any{"session_id": id, "epoch": epoch}
	defer o.mu.Unlock()
	if l.changing {
		return nil, &rpc.Error{Code: "handover_contended"}
	}
	if method == "runtime.writer" {
		if l.phase != serving && l.phase != adopted {
			return nil, staleEpoch()
		}
		reply["epoch"] = l.epoch
		return reply, nil
	}
	if method == "runtime.ownership" {
		if l.phase != adopted {
			return nil, staleEpoch()
		}
		reply["epoch"] = l.epoch
		return reply, nil
	}
	adopting := method == "runtime.prepare_adopt" || method == "runtime.adopt"
	if adopting {
		if len(record) == 0 || string(record) == "null" {
			return nil, &rpc.Error{Code: "invalid_request"}
		}
		if epoch < l.epoch || epoch == l.epoch && l.phase >= sealed {
			return nil, staleEpoch()
		}
		if l.phase == adopted && epoch == l.epoch {
			return reply, nil
		}
	} else {
		// A copy predating the first handoff can still be held by a
		// third runner. It can be fenced at the committed epoch, but
		// cannot accept a native command at that epoch.
		restore := l.phase == released && method == "runtime.prepare_release" && epoch > l.epoch
		if !restore && (epoch < l.epoch || l.phase >= adopted && epoch != l.epoch) {
			return nil, staleEpoch()
		}
		if !restore && l.phase >= sealed && l.seal != OfflineRecordFingerprint(record) {
			return nil, staleEpoch()
		}
		if method == "runtime.release" && l.phase == released {
			return reply, nil
		}
		if method == "runtime.seal" && l.phase >= sealed {
			return reply, nil
		}
		if method == "runtime.release" && l.phase != sealed {
			return nil, ErrBusy
		}
		if !restore && method == "runtime.prepare_release" && l.phase >= sealed {
			return nil, staleEpoch()
		}
	}
	if l.active != 0 {
		return nil, ErrBusy
	}
	// The target exited after the source was fenced. The same source
	// can keep its process once the host commits a higher epoch to it.
	retain := l.phase == sealed && adopting && l.seal == OfflineRecordFingerprint(record)
	l.changing = true
	o.mu.Unlock()
	var err error
	var snapshot json.RawMessage
	switch method {
	case "runtime.prepare_release", "runtime.seal":
		snapshot, err = g.Snapshot(id)
		if err == nil && method == "runtime.seal" && !bytes.Equal(record, snapshot) {
			err = ErrBusy
		}
	case "runtime.prepare_adopt":
		if !retain {
			err = g.PrepareAdopt(id, record)
		}
	case "runtime.adopt":
		if !retain {
			err = g.Adopt(id, record)
		}
	case "runtime.release":
		_, err = g.Release(id)
	}
	o.mu.Lock()
	l.changing = false
	if err != nil {
		return nil, err
	}
	switch method {
	case "runtime.prepare_release":
		reply["record"] = snapshot
	case "runtime.seal":
		l.epoch, l.phase, l.seal = epoch, sealed, OfflineRecordFingerprint(record)
	case "runtime.release":
		l.phase = released
	case "runtime.adopt":
		*l = lease{epoch: epoch, phase: adopted}
	}
	return reply, nil
}

// NativeMutation covers session commands, including resume, while reads
// and delivery of existing events remain available through a handover.
func NativeMutation(method string) bool {
	switch method {
	case "session.items", "session.watch", "session.unwatch", "session.info", "session.item", "session.image", "session.visualization", proto.MethodSessionCatalog:
		return false
	}
	return strings.HasPrefix(method, "session.") || method == proto.MethodBackgroundTaskStop
}

// batch reserves only the entries that can change. A replay cannot
// overwrite a later live adoption or resurrect a released writer.
func (o *Ownership) batch(g offlineGeneration, entries []OfflineTransfer, release bool) error {
	o.mu.Lock()
	ready := make([]OfflineTransfer, 0, len(entries))
	indices := make([]int, 0, len(entries))
	for i := range entries {
		e := &entries[i]
		l := o.session(e.SessionID)
		switch {
		case l.changing || l.active != 0:
			e.Refuse(ErrBusy)
		case release && l.phase == released && l.epoch+1 == e.Epoch, !release && l.phase == adopted && l.epoch == e.Epoch:
			// Already committed.
		case e.Epoch <= l.epoch && l.phase != unbound, release && l.phase == sealed:
			e.Refuse(staleEpoch())
		default:
			l.changing = true
			ready = append(ready, *e)
			indices = append(indices, i)
		}
	}
	o.mu.Unlock()
	if len(ready) == 0 {
		return nil
	}
	var err error
	if release {
		err = g.ReleaseOffline(ready, true)
	} else {
		err = g.AdoptOffline(ready)
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	for j, i := range indices {
		e := ready[j]
		entries[i] = e
		l := o.session(e.SessionID)
		l.changing = false
		if err == nil && e.Error == nil {
			if release {
				*l = lease{epoch: e.Epoch - 1, phase: released}
			} else {
				*l = lease{epoch: e.Epoch, phase: adopted}
			}
		}
	}
	return err
}
