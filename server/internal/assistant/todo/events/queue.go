package events

import (
	"context"
	"slices"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
)

type notice struct {
	change   *assistantwire.TodoChangedEvent
	decision *assistantwire.TodoDecisionEvent
}

// Decision queues a persisted decision with the Todo's current title and thread.
func (d *Domain) Decision(id string, decision assistantwire.TodoEventDecision) {
	if !d.Enabled() {
		return
	}
	if m, exists := d.source.Mark(id); exists {
		d.enqueue(notice{decision: &assistantwire.TodoDecisionEvent{
			ID: id, Title: m.Title, Thread: m.eventThread(), Decision: decision,
		}})
	}
}

// enqueue keeps writes independent of publication and retains arrival order.
func (d *Domain) enqueue(n notice) {
	d.qmu.Lock()
	defer d.qmu.Unlock()
	if c := n.change; c != nil {
		for i, old := range d.pending {
			if old.change == nil || old.change.ID != c.ID {
				continue
			}
			if merged, keep := assistantwire.MergeTodoChanged(*old.change, *c); keep {
				d.pending[i].change = &merged
			} else {
				d.pending = slices.Delete(d.pending, i, i+1)
			}
			return
		}
	}
	if len(d.pending) >= eventLimit {
		d.pending = d.pending[1:]
		if !d.dropped {
			d.dropped = true
			d.log("todos: the extensions are behind: the oldest of %d waiting todo events is dropped", eventLimit)
		}
	}
	d.pending = append(d.pending, n)
	if !d.running {
		d.running = true
		go d.send()
	}
}

func (d *Domain) send() {
	for {
		d.qmu.Lock()
		if len(d.pending) == 0 {
			d.running = false
			d.dropped = false
			d.qmu.Unlock()
			return
		}
		n := d.pending[0]
		d.pending = d.pending[1:]
		d.qmu.Unlock()
		if n.change != nil {
			if d.publisher.PublishChanged(*n.change) != nil {
				d.log("todos: %s could not be told to the extensions", assistantwire.EventTodoChanged)
			}
			continue
		}
		switch d.decisionVerdict(n.decision.ID) {
		case Hidden:
			continue
		case Untold:
			d.hold(n)
			continue
		}
		d.qmu.Lock()
		if len(d.held) == 0 {
			d.heldTries = 0
		}
		d.qmu.Unlock()
		if d.publisher.PublishDecision(*n.decision) != nil {
			d.log("todos: %s could not be told to the extensions", assistantwire.EventTodoDecision)
		}
	}
}

func (d *Domain) decisionVerdict(id string) Verdict {
	d.qmu.Lock()
	behind := slices.ContainsFunc(d.held, func(n notice) bool { return n.decision.ID == id })
	d.qmu.Unlock()
	if behind {
		return Untold
	}
	ctx, cancel := context.WithTimeout(d.context(), noticeTimeout)
	defer cancel()
	return d.verdicts(ctx, []string{id}, nil)[id]
}

// hold saves an undecided decision for retry before later decisions for the same Todo.
func (d *Domain) hold(n notice) {
	d.qmu.Lock()
	if len(d.held) >= eventLimit {
		d.held = d.held[1:]
		d.log("todos: %d todo events wait for their verdict: the oldest is dropped", eventLimit)
	}
	d.held = append(d.held, n)
	arm := !d.heldArmed
	d.heldArmed = true
	delay := retryDelay(d.heldTries)
	d.qmu.Unlock()
	if arm {
		d.after(delay, d.releaseHeld)
	}
}

func (d *Domain) releaseHeld() {
	d.qmu.Lock()
	d.heldArmed = false
	if len(d.held) == 0 || d.context().Err() != nil {
		d.qmu.Unlock()
		return
	}
	d.pending = append(d.held, d.pending...)
	d.held = nil
	d.heldTries++
	start := !d.running
	d.running = true
	d.qmu.Unlock()
	if start {
		go d.send()
	}
}
