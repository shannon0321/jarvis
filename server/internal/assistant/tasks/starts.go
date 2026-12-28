package tasks

import (
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// Start is the completion of one in-flight attempt, shared by every caller waiting on it.
type Start struct {
	done      chan struct{}
	agent     proto.Session
	uncertain bool
}

// Wait reads the result only after the attempt has published it.
func (s *Start) Wait(limit time.Duration) (agent proto.Session, uncertain, completed bool) {
	timer := time.NewTimer(limit)
	defer timer.Stop()
	select {
	case <-s.done:
		return s.agent, s.uncertain, true
	case <-timer.C:
		return proto.Session{}, false, false
	}
}

func (d *Domain) ClaimStart(id string) (*Start, bool) {
	d.startsMu.Lock()
	defer d.startsMu.Unlock()
	if current := d.starts[id]; current != nil {
		return current, false
	}
	start := &Start{done: make(chan struct{})}
	d.starts[id] = start
	return start, true
}

func (d *Domain) StartStatus(id string) (binding, starting bool) {
	d.startsMu.Lock()
	defer d.startsMu.Unlock()
	return d.bindings[id], d.starts[id] != nil
}

// ClaimBinding serializes a plan takeover with retries and ordinary starts.
func (d *Domain) ClaimBinding(id string) (*Start, bool) {
	d.startsMu.Lock()
	defer d.startsMu.Unlock()
	if current := d.starts[id]; current != nil {
		return nil, d.bindings[id]
	}
	start := &Start{done: make(chan struct{})}
	d.starts[id], d.bindings[id] = start, true
	return start, false
}

// OwnsStart distinguishes the current claimant from an earlier plan attempt.
func (d *Domain) OwnsStart(id string, start *Start) bool {
	d.startsMu.Lock()
	defer d.startsMu.Unlock()
	return start != nil && d.starts[id] == start
}

func (d *Domain) FinishStart(id string, start *Start, agent proto.Session, uncertain bool) {
	d.startsMu.Lock()
	defer d.startsMu.Unlock()
	d.finishStart(id, start, agent, uncertain)
}

func (d *Domain) finishStart(id string, start *Start, agent proto.Session, uncertain bool) {
	if start == nil || d.starts[id] != start {
		return
	}
	delete(d.bindings, id)
	delete(d.starts, id)
	start.agent, start.uncertain = agent, uncertain
	close(start.done)
}
