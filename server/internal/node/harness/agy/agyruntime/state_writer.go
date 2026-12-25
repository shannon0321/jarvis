package agyruntime

import (
	"sync"

	"github.com/shannon0321/jarvis/server/internal/managerconf"
)

// stateWriter puts the inventory's snapshots in State off Runtime.mu. A save
// under the lock only takes a snapshot; one write at a time puts the newest
// in State, so neither a slow disk nor its fsyncs hold the lock an approval
// or the CLI's next update waits for.
type stateWriter struct {
	// mu orders writes. Take it before Runtime.mu, never under it.
	mu sync.Mutex
	// pending is the newest snapshot State does not hold yet; seq numbers
	// the snapshots; writing is set while a writer runs. Under Runtime.mu.
	pending []byte
	seq     uint64
	writing bool
}

// queueStateLocked makes raw the snapshot State is to hold and starts a
// writer unless one runs. r.mu is held.
func (r *Runtime) queueStateLocked(raw []byte) {
	r.state.seq++
	r.state.pending = raw
	if !r.state.writing {
		r.state.writing = true
		go r.writeStates()
	}
}

// writeStates writes snapshots until State holds the newest, then ends. A
// failed write keeps its snapshot for the next save or sync.
func (r *Runtime) writeStates() {
	for {
		err := r.syncState()
		r.mu.Lock()
		done := err != nil || r.state.pending == nil
		if done {
			r.state.writing = false
		}
		r.mu.Unlock()
		if err != nil && r.cfg.Logf != nil {
			r.cfg.Logf("agy: write %s: %v", r.cfg.State, err)
		}
		if done {
			return
		}
	}
}

// syncState returns once State holds every snapshot taken before the call.
func (r *Runtime) syncState() error {
	r.state.mu.Lock()
	defer r.state.mu.Unlock()
	r.mu.Lock()
	raw, seq := r.state.pending, r.state.seq
	r.mu.Unlock()
	if raw == nil {
		return nil
	}
	if err := r.writeStateLocked(raw); err != nil {
		return err
	}
	r.mu.Lock()
	if r.state.seq == seq {
		r.state.pending = nil
	}
	r.mu.Unlock()
	return nil
}

// takeStateLocked removes the snapshot not yet written and returns it. r.mu is held.
func (r *Runtime) takeStateLocked() []byte {
	raw := r.state.pending
	r.state.pending = nil
	return raw
}

// writeStateLocked writes raw to State; nil writes nothing. r.state.mu is held.
func (r *Runtime) writeStateLocked(raw []byte) error {
	if raw == nil {
		return nil
	}
	return managerconf.WriteFileAtomic(r.cfg.State, raw, 0o600)
}
