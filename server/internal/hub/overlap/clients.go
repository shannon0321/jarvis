package overlap

import (
	"context"
	"slices"
	"strings"
	"sync"
)

// Clients joins the existing HTTP and channel receipts at a Manager cut.
// Ownership of payloads, retries and delivery outcomes stays with each sender.
type Clients struct {
	mu      sync.Mutex
	epoch   uint64
	hold    chan struct{}
	live    map[*Operation]bool
	results map[string]string
	queues  map[string][]*Operation
}

type ClientReceipt struct {
	ID    string `json:"id"`
	State string `json:"state"`
}
type ClientSnapshot struct {
	Epoch            uint64          `json:"epoch"`
	Held             bool            `json:"held"`
	InFlight         int             `json:"in_flight"`
	AnonymousWaiting int             `json:"anonymous_waiting"`
	Complete         bool            `json:"inventory_complete"`
	Waiting          []string        `json:"waiting"`
	Receipts         []ClientReceipt `json:"receipts"`
}

type Operation struct {
	owner   *Clients
	id, key string
	ready   chan struct{}
	cohort  bool
}

// Observe consumes the installation owner's decision. The publisher reads
// through the same Hub slot until the last original has a result.
func (c *Clients) Observe(epoch uint64, hold bool) ClientSnapshot {
	c.mu.Lock()
	defer c.mu.Unlock()
	if epoch > c.epoch && c.hold == nil {
		c.epoch, c.results = epoch, make(map[string]string)
	}
	if epoch == c.epoch && hold && c.hold == nil {
		c.hold = make(chan struct{})
		for op := range c.live {
			op.cohort = true
		}
	} else if epoch == c.epoch && !hold && c.hold != nil {
		close(c.hold)
		c.hold = nil
	}
	s := ClientSnapshot{Epoch: c.epoch, Held: c.hold != nil, Complete: c.epoch == epoch, Waiting: []string{}, Receipts: []ClientReceipt{}}
	for op, waiting := range c.live {
		if !op.cohort {
			continue
		}
		if waiting {
			if op.id != "" {
				s.Waiting = append(s.Waiting, op.id)
			} else {
				s.AnonymousWaiting++
			}
		} else {
			s.InFlight++
		}
	}
	for id, state := range c.results {
		s.Receipts = append(s.Receipts, ClientReceipt{id, state})
	}
	slices.Sort(s.Waiting)
	slices.SortFunc(s.Receipts, func(a, b ClientReceipt) int { return strings.Compare(a.ID, b.ID) })
	return s
}

// Enter holds the caller's original request before dispatch. An ordered
// owner message cannot pass a predecessor still waiting for its reply.
func (c *Clients) Enter(ctx context.Context, id, key string) (*Operation, bool) {
	c.mu.Lock()
	op := c.begin(id, key)
	if key != "" && (c.hold != nil || len(c.queues[key]) > 0) {
		op.ready = make(chan struct{})
		c.queues[key] = append(c.queues[key], op)
	}
	c.live[op] = true
	for c.hold != nil || op.ready != nil && c.queues[key][0] != op {
		wait := c.hold
		if wait == nil {
			wait = op.ready
		}
		c.mu.Unlock()
		select {
		case <-ctx.Done():
			return op, false
		case <-wait:
		}
		c.mu.Lock()
	}
	c.live[op] = false
	c.mu.Unlock()
	return op, ctx.Err() == nil
}

// Reply joins a channel send already initiated by the Manager. Holding it
// behind the very Manager it needs to answer would deadlock the handover.
func (c *Clients) Reply(id string) *Operation {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.begin(id, "")
}

func (c *Clients) begin(id, key string) *Operation {
	if c.live == nil {
		c.live = make(map[*Operation]bool)
		c.queues = make(map[string][]*Operation)
	}
	op := &Operation{owner: c, id: id, key: key, cohort: c.hold != nil}
	c.live[op] = false
	return op
}

// Finish follows the actual receipt write. An unknown answer never licenses
// sending the effect again.
func (op *Operation) Finish(state string) {
	c := op.owner
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.live, op)
	if op.ready != nil {
		q := c.queues[op.key]
		i := slices.Index(q, op)
		q = slices.Delete(q, i, i+1)
		if len(q) == 0 {
			delete(c.queues, op.key)
		} else {
			c.queues[op.key] = q
			if i == 0 {
				close(q[0].ready)
			}
		}
	}
	if !op.cohort || op.id == "" {
		return
	}
	switch state {
	case "done", "delivered":
		state = "completed"
	case "failed":
	default:
		state = "uncertain"
	}
	if old := c.results[op.id]; old != "" && old != state {
		state = "uncertain"
	}
	c.results[op.id] = state
}
