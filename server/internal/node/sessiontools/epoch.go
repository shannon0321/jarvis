package sessiontools

import (
	"errors"
	"strconv"
	"sync"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
)

// Epochs holds the authorized role versions of this runtime connection.
// Its lifetime is bounded by the connection's ticket generation, a runner's across its host's restarts (Restore).
type Epochs struct {
	mu       sync.Mutex
	bindings map[string]catalogEpoch
	save     func(map[string]EpochState)
}

// EpochState is one session's binding as it is kept between connections.
type EpochState struct {
	Epoch int  `json:"epoch"`
	Ready bool `json:"ready"`
}

// Restore takes bindings kept from an earlier connection of the same runner (a ticket signed then holds now). A
// binding this connection has already, at the same epoch or a newer one, is kept: no epoch goes back.
func (b *Epochs) Restore(kept map[string]EpochState) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for session, k := range kept {
		if current, present := b.bindings[session]; present && current.epoch >= k.Epoch {
			continue
		}
		if b.bindings == nil {
			b.bindings = make(map[string]catalogEpoch)
		}
		b.bindings[session] = catalogEpoch{epoch: k.Epoch, ready: k.Ready}
	}
}

// Persist runs save with every binding after each change, to Restore them on the next connection.
func (b *Epochs) Persist(save func(map[string]EpochState)) {
	b.mu.Lock()
	b.save = save
	b.mu.Unlock()
}

// changedLocked hands the bindings to save (b.mu held).
func (b *Epochs) changedLocked() {
	if b.save == nil {
		return
	}
	out := make(map[string]EpochState, len(b.bindings))
	for session, e := range b.bindings {
		out[session] = EpochState{Epoch: e.epoch, Ready: e.ready}
	}
	b.save(out)
}

type catalogEpoch struct {
	epoch int
	ready bool
}

func (b *Epochs) Activate(req assistantwire.PrepareToolsRequest) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	current, present := b.bindings[req.SessionID]
	if present && req.Epoch < current.epoch {
		return errors.New("the Persona session tool epoch changed")
	}
	if b.bindings == nil {
		b.bindings = make(map[string]catalogEpoch)
	}
	if !present || current.epoch != req.Epoch {
		b.bindings[req.SessionID] = catalogEpoch{epoch: req.Epoch}
		b.changedLocked()
	}
	return nil
}

func (b *Epochs) Ready(req assistantwire.PrepareToolsRequest) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	current := b.bindings[req.SessionID]
	return current.ready && current.epoch == req.Epoch
}

func (b *Epochs) MarkReady(req assistantwire.PrepareToolsRequest) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if current, present := b.bindings[req.SessionID]; present && current.epoch == req.Epoch {
		b.bindings[req.SessionID] = catalogEpoch{epoch: req.Epoch, ready: true}
		b.changedLocked()
	}
}

func (b *Epochs) Key(session string) string {
	b.mu.Lock()
	defer b.mu.Unlock()
	epoch, present := b.bindings[session]
	if !present {
		return "unbound"
	}
	return strconv.Itoa(epoch.epoch)
}
