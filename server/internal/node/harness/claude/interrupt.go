package claude

import (
	"context"
	"errors"
	"slices"
	"sync"

	"github.com/shannon0321/jarvis/server/internal/node/harness"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

type interruptFlight struct {
	worker   *worker
	finished chan struct{}
	drained  chan struct{}
	result   func()
}

// Claude's control message addresses the whole worker. A follow-up can be
// admitted as soon as both the control response and the old foreground result
// pass through the decoder.
func (c *connection) beginInputRPC(ctx context.Context, s *session) (context.Context, func(), error) {
	for {
		s.mu.Lock()
		stop := s.interruption
		if stop == nil {
			input, cancel := context.WithCancel(ctx)
			s.cancelInputRPC = cancel
			s.mu.Unlock()
			return input, func() {
				s.mu.Lock()
				s.cancelInputRPC = nil
				cancel()
				s.mu.Unlock()
			}, nil
		}
		s.mu.Unlock()
		select {
		case <-ctx.Done():
			return nil, nil, ctx.Err()
		case <-stop.finished:
		}
	}
}

func (c *connection) interrupt(ctx context.Context, s *session, clear bool) (any, error) {
	cancelled := 0
	s.mu.Lock()
	if clear && len(s.order) > 0 {
		// The native worker already has these inputs. Finish any pending write,
		// then cancel by UUID before interrupt can advance its queue.
		if s.cancelInputRPC != nil {
			s.cancelInputRPC()
		}
		s.mu.Unlock()
		s.op.Lock()
		defer s.op.Unlock()
		s.mu.Lock()
		queue := slices.Clone(s.order)
		s.mu.Unlock()
		// Well inside the caller's own wait: its answer has to arrive while someone still waits for it.
		wait, stop := context.WithTimeout(ctx, c.cfg.ControlTimeout/3)
		defer stop()
		for _, id := range queue {
			result, err := c.cancelInput(wait, s, params{MessageUUID: id})
			if errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil {
				// The worker does not answer. Without its process neither the turn nor a queued input can run.
				cancelled += c.endWorker(s)
				return map[string]any{"settled": true, "cancelled_queued": cancelled}, nil
			}
			if err != nil {
				return nil, err
			}
			if result.Cancelled {
				cancelled++
			}
		}
		s.mu.Lock()
		if len(s.order) != 0 {
			s.mu.Unlock()
			return nil, refuse("queue_not_cleared")
		}
	}
	receipt := map[string]any{"settled": true}
	if clear {
		receipt["cancelled_queued"] = cancelled
	}
	if s.cancelInputRPC != nil {
		s.cancelInputRPC()
	}
	if s.launching != nil {
		s.launching()
	}
	if s.worker == nil || s.turn == "" || s.interruption != nil {
		s.mu.Unlock()
		return receipt, nil
	}
	stop := &interruptFlight{worker: s.worker, finished: make(chan struct{}), drained: make(chan struct{})}
	stop.result = sync.OnceFunc(func() { close(stop.drained) })
	s.interruption = stop
	s.cancelCards(stop.worker)
	id, turn := s.row.SessionID, s.liveTurn
	s.resetTurn(proto.StatusIdle)
	s.row.TurnInterrupted = true
	s.row.Compaction = nil
	s.row.UpdatedAt = c.cfg.Clock.Now().UTC()
	s.mu.Unlock()
	go c.finishInterrupt(s, stop)
	go c.publishInterrupt(id, turn.Turn)
	return receipt, nil
}

// endWorker stops the process of s, and with it its turn, queue and background work. The next message resumes the
// conversation in a new process.
func (c *connection) endWorker(s *session) int {
	s.mu.Lock()
	w := s.worker
	s.worker = nil
	s.cancelCards(w)
	id, turn := s.row.SessionID, s.liveTurn.Turn
	if s.turn != "" {
		s.row.TurnInterrupted = true
	}
	s.resetTurn(proto.StatusIdle)
	cancelled := len(s.order)
	s.discardQueue()
	c.clearDeltas(s)
	s.row.UpdatedAt = c.cfg.Clock.Now().UTC()
	harness.EndWork(&s.row, s.row.UpdatedAt)
	rec := s.record()
	s.mu.Unlock()
	if w != nil {
		w.stop()
	}
	c.keepLogged(rec)
	go c.publishInterrupt(id, turn)
	return cancelled
}

func (c *connection) publishInterrupt(id string, turn uint32) {
	if turn != 0 {
		_ = c.peer.NotifyContext(c.ctx, proto.EventTurnEnded, proto.TurnBoundary{SessionID: id, Turn: turn})
	}
	c.publishSoon()
}

func (c *connection) finishInterrupt(s *session, stop *interruptFlight) {
	ctx, cancel := context.WithTimeout(c.ctx, c.cfg.ControlTimeout)
	defer cancel()
	w := stop.worker
	_, err := w.control(ctx, c.cfg.ControlTimeout, map[string]any{"subtype": "interrupt"})
	if err == nil {
		select {
		case <-stop.drained:
		case <-w.done:
		case <-ctx.Done():
			err = ctx.Err()
		}
	}
	if err != nil {
		if c.ctx.Err() == nil {
			c.cfg.Logf("claude: interrupt did not settle: %v", err)
		}
		w.stop()
	}
	var rec *stored
	detached := false
	s.mu.Lock()
	if err != nil && s.worker == w {
		// follow() returns early once s.worker != w, so settle the stopped worker's offline state here;
		// otherwise stale background tasks, subagents or queued inputs keep s.quiet() false forever.
		s.worker = nil
		detached = true
		c.finishTurn(s, proto.StatusOffline)
		s.discardQueue()
		s.cancelCards(w)
		c.clearDeltas(s)
	}
	if s.modelResult == nil && c.ctx.Err() == nil {
		v := s.record()
		rec = &v
	}
	s.mu.Unlock()
	// Keep the interrupt barrier until the stopped row has been saved. The next input can then persist its own turn.
	if rec != nil {
		c.keepLogged(*rec)
	}
	s.mu.Lock()
	s.interruption = nil
	close(stop.finished)
	if s.worker == w {
		c.askContext(s, w) // an answer that came meanwhile was dropped with the rest of the turn
	}
	s.mu.Unlock()
	if detached {
		c.publishSoon()
	}
}
