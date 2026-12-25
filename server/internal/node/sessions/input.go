package sessions

import (
	"sync"
	"time"
)

// LostInput represents a first message that has yet to reach the agent.
type LostInput struct {
	Reason string
	At     time.Time
}

type inputState struct {
	mu   sync.Mutex
	lost map[string]LostInput
}

func (d *Domain) RecordLostInput(id, reason string, at time.Time) {
	d.inputs.mu.Lock()
	defer d.inputs.mu.Unlock()
	if d.inputs.lost == nil {
		d.inputs.lost = make(map[string]LostInput)
	}
	d.inputs.lost[id] = LostInput{Reason: reason, At: at}
}

func (d *Domain) LostInput(id string) (LostInput, bool) {
	d.inputs.mu.Lock()
	defer d.inputs.mu.Unlock()
	p, ok := d.inputs.lost[id]
	return p, ok
}

func (d *Domain) ClearLostInput(id string) {
	d.inputs.mu.Lock()
	defer d.inputs.mu.Unlock()
	delete(d.inputs.lost, id)
}
