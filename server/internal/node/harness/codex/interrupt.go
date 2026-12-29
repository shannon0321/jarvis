package codex

import (
	"context"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

type companionInput struct {
	cancel context.CancelFunc
	start  bool
	stop   *companionInterrupt
}

type companionInterrupt struct {
	done     chan struct{}
	accepted chan string
}

type turnStartReply struct {
	Turn   nativeTurn `json:"turn"`
	Model  string     `json:"model"`
	Effort string     `json:"reasoningEffort"`
}

func (r *Runtime) beginInputRPC(ctx context.Context, s *companionSession, message string) (context.Context, *companionInput, error) {
	for {
		r.mu.Lock()
		stop := s.interruption
		if stop == nil {
			input, cancel := context.WithCancel(ctx)
			rpc := &companionInput{cancel: cancel}
			s.pendingInput, s.inputRPC = message, rpc
			r.mu.Unlock()
			return input, rpc, nil
		}
		r.mu.Unlock()
		select {
		case <-ctx.Done():
			return nil, nil, ctx.Err()
		case <-stop.done:
		}
	}
}

func (r *Runtime) endInputRPC(s *companionSession, input *companionInput) {
	r.mu.Lock()
	s.pendingInput, s.inputRPC = "", nil
	r.mu.Unlock()
	input.cancel()
}

// Until turn/start discloses the native ID, an interrupted caller can leave,
// while the companion keeps the reply long enough to target precisely its turn.
func (r *Runtime) startTurn(ctx, inputCtx context.Context, s *companionSession, input *companionInput, params any) (turnStartReply, error) {
	r.mu.Lock()
	if err := inputCtx.Err(); err != nil {
		r.mu.Unlock()
		return turnStartReply{}, err
	}
	input.start = true
	s.permissionTurn = ""
	app := s.process
	r.mu.Unlock()

	reply := make(chan struct {
		value turnStartReply
		err   error
	}, 1)
	go func() {
		deadline := time.Now().Add(30 * time.Second)
		if requested, ok := ctx.Deadline(); ok && requested.Before(deadline) {
			deadline = requested
		}
		native, cancel := context.WithDeadline(app.ctx, deadline)
		defer cancel()
		stopCaller := context.AfterFunc(ctx, func() {
			r.mu.Lock()
			defer r.mu.Unlock()
			if input.stop == nil {
				cancel()
			}
		})
		defer stopCaller()
		var value turnStartReply
		err := app.wire.Call(native, "turn/start", params, &value)
		r.mu.Lock()
		input.start = false
		if stop := input.stop; stop != nil {
			r.captureInterruptedStart(s, stop, value.Turn.ID)
		}
		r.mu.Unlock()
		reply <- struct {
			value turnStartReply
			err   error
		}{value, err}
	}()
	select {
	case result := <-reply:
		return result.value, result.err
	case <-inputCtx.Done():
		return turnStartReply{}, inputCtx.Err()
	}
}

func (r *Runtime) interrupt(s *companionSession) (any, error) {
	r.mu.Lock()
	if s.row.IsSubagent {
		r.mu.Unlock()
		return nil, &rpc.Error{Code: "unsupported"}
	}
	ack := map[string]bool{"settled": true}
	if fl := r.starts[s.row.SessionID]; fl != nil && fl.cancel != nil {
		fl.cancel()
	}
	if s.row.SourceThreadID != "" {
		if fl := r.starts[s.row.SourceThreadID]; fl != nil && fl.cancel != nil {
			fl.cancel()
		}
	}
	if s.interruption != nil {
		r.mu.Unlock()
		return ack, nil
	}
	input, app, turn, thread, recovery := s.inputRPC, s.process, s.turn, s.row.SourceThreadID, s.recovery
	if recovery != nil {
		s.recovery = nil
		recovery.cancel()
	}
	if app == nil || turn == "" && (input == nil || !input.start) {
		if input != nil {
			input.cancel()
		}
		if recovery != nil {
			boundary := s.liveTurn
			s.row.Status = proto.StatusIdle
			s.row.TurnInterrupted = true
			s.row.UpdatedAt, s.row.Compaction = r.cfg.Clock.Now().UTC(), nil
			s.row.SetStartPhase("")
			s.row.SetTurnPhase("", "")
			s.toolsOver()
			s.liveTurn, s.liveInputTurn = proto.LiveAnchor{}, ""
			r.mu.Unlock()
			go func() {
				r.mu.Lock()
				defer r.mu.Unlock()
				if s.turn == "" && s.recovery == nil && s.ready {
					if boundary.Turn != 0 {
						r.notify(proto.EventTurnEnded, proto.TurnBoundary{SessionID: s.row.SessionID, Turn: boundary.Turn})
					}
					r.deltaLocked(s, "", "")
				}
				r.keepLocked()
				r.publishLocked()
			}()
			return ack, nil
		}
		r.mu.Unlock()
		return ack, nil
	}
	stop := &companionInterrupt{done: make(chan struct{})}
	s.interruption = stop
	if turn == "" {
		stop.accepted = make(chan string, 1)
		input.stop = stop
	} else {
		r.markInterrupted(s, turn)
	}
	if input != nil {
		input.cancel()
	}
	boundary := s.liveTurn
	s.row.Status, s.turn = proto.StatusIdle, ""
	s.row.TurnInterrupted = true
	s.row.UpdatedAt, s.row.Compaction = r.cfg.Clock.Now().UTC(), nil
	s.row.SetStartPhase("")
	s.row.SetTurnPhase("", "")
	s.toolsOver()
	s.liveTurn, s.liveInputTurn = proto.LiveAnchor{}, ""
	clear(s.deltas)
	clear(s.reasoning)
	app.turnStateLocked(s, nativeTurn{ID: turn}, false)
	accepted := stop.accepted
	r.mu.Unlock()

	go r.finishInterrupt(s, app, stop, accepted, thread, turn)
	go func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		if s.turn == "" && s.ready {
			if boundary.Turn != 0 {
				r.notify(proto.EventTurnEnded, proto.TurnBoundary{SessionID: s.row.SessionID, Turn: boundary.Turn})
			}
			r.deltaLocked(s, "", "")
		}
		r.keepLocked()
		r.publishLocked()
	}()
	return ack, nil
}

func (r *Runtime) markInterrupted(s *companionSession, turn string) {
	if s.interrupted == nil {
		s.interrupted = make(map[string]bool)
	}
	s.interrupted[turn], s.lastTurn = true, turn
}

func (r *Runtime) captureInterruptedStart(s *companionSession, stop *companionInterrupt, turn string) {
	if stop.accepted != nil {
		if turn != "" {
			r.markInterrupted(s, turn)
		}
		stop.accepted <- turn
		stop.accepted = nil
	}
}

func (r *Runtime) finishInterrupt(s *companionSession, app *companion, stop *companionInterrupt, accepted <-chan string, thread, turn string) {
	if accepted != nil {
		select {
		case turn = <-accepted:
		case <-app.ctx.Done():
		}
	}
	if turn != "" {
		ctx, cancel := context.WithTimeout(app.ctx, 5*time.Second)
		err := app.wire.Call(ctx, "turn/interrupt", map[string]string{"threadId": thread, "turnId": turn}, nil)
		cancel()
		if err != nil && r.cfg.Logf != nil && app.ctx.Err() == nil {
			r.cfg.Logf("%s: interrupt did not settle: %v", r.cfg.Dialect, err)
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if turn != "" {
		app.cancelCardsLocked(s, turn)
	}
	s.interruption = nil
	close(stop.done)
}
