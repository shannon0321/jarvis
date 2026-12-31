package agyruntime

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/node/harness"
	"github.com/shannon0321/jarvis/server/internal/node/harness/agy/agyruntime/acp"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

func running(s row) bool {
	return s.Status == proto.StatusWorking || s.Status == proto.StatusBlocked
}

func (s row) hasInput() bool { return s.ActiveTurn != nil || len(s.PendingInputs) != 0 }

// unfinished: a turn, an input or work in the background was under way when s was written.
func unfinished(s row) bool {
	return running(s) || s.hasInput() || len(s.Background) != 0 || slices.ContainsFunc(s.Subagents, func(child proto.Subagent) bool { return child.Running })
}

func (s row) tracksInput(c *turnCursor) bool {
	return s.ActiveTurn == c || slices.Contains(s.PendingInputs, c)
}

func (s *row) clearForeground() {
	s.Status, s.ActiveTurn, s.PendingInputs, s.ActiveApplied = proto.StatusIdle, nil, nil, false
	s.Activity, s.ActivityAt = "", nil
	s.SetStartPhase("")
	s.SetTurnPhase("", "")
}

// retireInputLocked reconciles the accepted order with the prompts still in
// flight. Between reserveInput and prompt an input belongs to its RPC alone.
// Never reconstruct the queue from turns: an interrupt has already withdrawn
// those cursors even if the server has yet to reply.
func (r *Runtime) retireInputLocked(s *row, ended *turnCursor) bool {
	live := make(map[*turnCursor]bool, len(r.turns[s.SessionID])+1)
	for _, t := range r.turns[s.SessionID] {
		live[t.cursor] = true
	}
	if flight := r.pending[s.SessionID]; flight != nil && flight.cursor != nil {
		live[flight.cursor] = true
	}
	delete(live, ended)
	count := len(s.PendingInputs)
	if count > 0 {
		s.PendingInputs = slices.DeleteFunc(slices.Clone(s.PendingInputs), func(c *turnCursor) bool { return !live[c] })
	}
	if live[s.ActiveTurn] || s.ActiveTurn == nil && len(s.PendingInputs) == 0 {
		return len(s.PendingInputs) != count
	}
	pending := s.PendingInputs
	s.clearForeground()
	if len(pending) != 0 {
		s.Status, s.ActiveTurn, s.PendingInputs = proto.StatusWorking, pending[0], pending[1:]
		s.SetTurnPhase(proto.TurnPhaseSubmitting, "")
	} else if wake := r.wakes[s.SessionID]; wake != nil {
		s.showWake(wake)
	}
	return true
}

func (r *Runtime) change(id string, edit func(*row) error) error {
	r.mu.Lock()
	s := r.sessions[id]
	err := edit(&s)
	if err == nil {
		err = r.persistLocked(s)
	}
	r.mu.Unlock()
	if err == nil {
		r.publish()
	}
	return err
}

// A send owns its cancellable native admission. An interrupt replaces that ownership
// with a barrier until the session-scoped cancel has been sent.
type turnRPC struct {
	done   chan struct{}
	cancel context.CancelFunc
	native *native
	cursor *turnCursor
	media  int // the media budget notice level this input carries (media_budget.go)
}

func (r *Runtime) send(ctx context.Context, id string, p parameters) error {
	s, ctx, flight, err := r.lockTurnRPC(ctx, id)
	if err != nil {
		return err
	}
	defer r.finishTurnRPC(id, flight)
	if p.MessageID != "" {
		r.mu.Lock()
		for _, t := range r.turns[id] {
			if t.cursor.ClientMessage == p.MessageID {
				r.mu.Unlock()
				if !t.accepted() {
					return nativeSendFailure(context.DeadlineExceeded)
				}
				return nil
			}
		}
		r.mu.Unlock()
	}
	if p.WaitForIdle && (running(s) || len(s.PendingInputs) != 0) || p.Automatic && waitingForPriorityInput(s) {
		return &rpc.Error{Code: assistantwire.CodeConversationBusy, Data: json.RawMessage(`{"delivered":"none"}`)}
	}
	if s.Archived {
		return &rpc.Error{Code: "not_found", Message: "Antigravity session is archived"}
	}
	r.mu.Lock()
	warm := r.natives[id]
	quiet := warm != nil && r.quietBlockerLocked(id, r.sessions[id], flight) == ""
	r.mu.Unlock()
	err = r.sendTurn(ctx, s, flight, p)
	if errors.Is(err, acp.ErrUnwritten) && quiet && flight.native == warm && ctx.Err() == nil {
		// The idle server died between attachment and submission. The pipe
		// took no input, so the same admission can open its successor once.
		err = r.sendTurn(ctx, s, flight, p)
	}
	if errors.Is(err, acp.ErrUnwritten) {
		return nativeSendFailure(err)
	}
	return err
}

func waitingForPriorityInput(s row) bool {
	return s.ActiveTurn != nil && s.ActiveTurn.Priority && !s.ActiveApplied ||
		slices.ContainsFunc(s.PendingInputs, func(c *turnCursor) bool { return c.Priority })
}

// A fresh server reads the catalog immediately. A newer send, an interrupt
// or work still owned by this server takes precedence over the continuation.
func (r *Runtime) continueAfterCatalogFailure(failed row, n *native) {
	id := failed.SessionID
	ctx, cancel := context.WithTimeout(r.ctx, modelPatience)
	defer cancel()
	s, ctx, flight, err := r.lockTurnRPC(ctx, id)
	if err != nil {
		return
	}
	defer r.finishTurnRPC(id, flight)
	r.mu.Lock()
	quiet := r.natives[id] == n && r.quietBlockerLocked(id, r.sessions[id], flight) == ""
	r.mu.Unlock()
	if !quiet || s.Archived || s.UpdatedAt != failed.UpdatedAt || s.TurnErrorCode != modelCatalogUnavailable ||
		s.Model == "" || s.Model != n.appliedModel() || s.PermissionMode != failed.PermissionMode || !hasNativeStore(r.dataFor(n.conversation), n.conversation) {
		return
	}
	if err := r.sendTurn(ctx, s, flight, parameters{Text: prompts.RenderModelRetry(), Assistant: true}); err != nil && r.cfg.Logf != nil {
		r.cfg.Logf("agy: %s: could not continue after catalog refresh", id)
	}
}

func (r *Runtime) lockTurnRPC(ctx context.Context, id string) (row, context.Context, *turnRPC, error) {
	r.mu.Lock()
	interruptedAt := r.sessions[id].InterruptedAt
	for {
		s := r.sessions[id]
		if s.InterruptedAt != interruptedAt {
			r.mu.Unlock()
			return row{}, nil, nil, context.Canceled
		}
		flight := r.pending[id]
		if flight == nil && ctx.Err() == nil {
			input, cancel := context.WithCancel(ctx)
			flight = &turnRPC{done: make(chan struct{}), cancel: cancel}
			r.pending[id] = flight
			r.mu.Unlock()
			return s, input, flight, nil
		}
		r.mu.Unlock()
		if err := ctx.Err(); err != nil {
			return row{}, nil, nil, err
		}
		select {
		case <-ctx.Done():
			return row{}, nil, nil, ctx.Err()
		case <-flight.done:
			r.mu.Lock()
		}
	}
}

func (r *Runtime) finishTurnRPC(id string, flight *turnRPC) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.pending[id] == flight {
		delete(r.pending, id)
	}
	close(flight.done)
	if flight.cancel != nil {
		flight.cancel()
	}
}

// closeTurn ends an idle session's conversation in its server and stops it.
func (r *Runtime) closeTurn(ctx context.Context, id string) error {
	_, _, flight, err := r.lockTurnRPC(ctx, id)
	if err != nil {
		return err
	}
	defer r.finishTurnRPC(id, flight)
	r.mu.Lock()
	if r.quietBlockerLocked(id, r.sessions[id], flight) != "" {
		r.mu.Unlock()
		return &rpc.Error{Code: assistantwire.CodeConversationBusy, Message: "Wait for Antigravity to finish"}
	}
	n := r.natives[id]
	if n != nil {
		n.reaped = true
		delete(r.natives, id)
	}
	r.mu.Unlock()
	if n != nil {
		stop, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		if err := n.conn.Call(stop, acp.MethodSessionClose, acp.SessionID{SessionID: n.conversation}, nil); err != nil {
			r.cfg.Logf("agy: close conversation: %v", err)
		}
		_ = n.conn.Close()
	}
	return r.change(id, func(s *row) error {
		s.clearForeground()
		s.Status = proto.StatusOffline
		return nil
	})
}

func (r *Runtime) interrupt(id string) int {
	r.mu.Lock()
	input, s := r.pending[id], r.sessions[id]
	if input != nil && input.cancel == nil || input == nil && !running(s) && len(r.turns[id]) == 0 && !s.hasInput() && !hasRuntimeWork(s) {
		r.mu.Unlock()
		return 0
	}
	stop := &turnRPC{done: make(chan struct{})}
	r.pending[id] = stop
	n := r.natives[id]
	if input != nil {
		input.cancel()
		if input.native != nil {
			n = input.native
		}
	}
	at := time.Now().UTC()
	if !at.After(s.InterruptedAt) {
		at = s.InterruptedAt.Add(time.Nanosecond)
	}
	cancelled := len(s.PendingInputs)
	var withdrawn []*turnCursor
	for _, cursor := range append(slices.Clone(s.PendingInputs), s.ActiveTurn) {
		if cursor == nil || cursor.DispatchID == "" || cursor == s.ActiveTurn && s.ActiveApplied {
			continue
		}
		if !slices.ContainsFunc(r.turns[id], func(t *turn) bool { return t.cursor == cursor && t.started }) {
			withdrawn = append(withdrawn, cursor)
		}
	}
	s.TurnInterrupted = s.TurnInterrupted || running(s)
	s.clearForeground()
	s.UpdatedAt, s.InterruptedAt = at, at
	s.Background, s.BackgroundWorking = nil, false
	s.TurnErrorCode, s.TurnError, s.TurnErrorKind = "", "", ""
	if s.Compaction != nil && s.Compaction.State == proto.CompactionRunning {
		s.Compaction = nil
	}
	r.stopped[id] = true
	r.dropWakeLocked(id)
	if n != nil {
		n.held = heldPrompt{}
	}
	if work := r.live[id]; work != nil && work.settle(at, true) {
		r.applyWorkLocked(&s, work)
	}
	r.sessions[id] = s
	r.mu.Unlock()
	for _, cursor := range withdrawn {
		r.inputOutcome(id, cursor, true)
	}
	r.closeInteractions(id)
	go func() {
		defer r.finishTurnRPC(id, stop)
		// The cancel addresses the whole conversation: its running prompt,
		// subagents and background tasks.
		if n != nil && n.alive() {
			if err := n.conn.Notify(acp.MethodSessionCancel, acp.SessionID{SessionID: n.conversation}); err != nil {
				r.cfg.Logf("agy: cancel conversation: %v", err)
			}
		}
	}()
	go r.publishInterrupt(id, s.UpdatedAt)
	return cancelled
}

func (r *Runtime) publishInterrupt(id string, at time.Time) {
	r.mu.Lock()
	s := r.sessions[id]
	if s.Status == proto.StatusIdle && s.UpdatedAt == at {
		if err := r.saveInventoryLocked(); err != nil {
			r.cfg.Logf("agy: save interrupted turn: %v", err)
		}
		if r.peer != nil {
			_ = r.peer.Notify("session.delta", proto.SessionTextDelta{SessionID: id})
		}
	}
	r.mu.Unlock()
	r.publish()
}

func (r *Runtime) reserveInput(before, sent row, flight *turnRPC, at time.Time) bool {
	r.mu.Lock()
	if r.pending[sent.SessionID] != flight {
		r.mu.Unlock()
		return false
	}
	s := r.sessions[sent.SessionID]
	if flight.cursor != nil {
		if running(s) && s.ActiveTurn != nil {
			// Input sent while the agent works steers its running turn.
			s.PendingInputs = append(s.PendingInputs, flight.cursor)
		} else {
			harness.BeginTurn((*proto.Session)(&s.sessionRow))
			s.ActiveTurn, s.ActiveApplied = flight.cursor, false
			// What the CLI is at on its own goes into this turn (prompt): a call of it that runs is still what it does.
			if wake := r.wakes[sent.SessionID]; wake == nil || !r.liveLocked(sent.SessionID).runsInFront(wake.calls) {
				s.SetTurnPhase(proto.TurnPhaseSubmitting, "")
			}
		}
		s.Status, s.UpdatedAt = proto.StatusWorking, at
		s.WokeByTask, s.TurnInterrupted = false, false
		delete(r.stopped, sent.SessionID)
	}
	if s.Model == before.Model && s.Effort == before.Effort {
		s.Model, s.Effort = sent.Model, sent.Effort
	}
	if s.PermissionMode == before.PermissionMode {
		s.PermissionMode = sent.PermissionMode
	}
	s.Assistant = sent.Assistant
	s.Window, s.Main, s.ReleaseMinutes = sent.Window, sent.Main, sent.ReleaseMinutes
	s.setConversation(sent.Conversation)
	setNativeContext(&s, flight.native)
	if flight.cursor != nil {
		s.SetStartPhase(sent.StartPhase())
		s.MediaNotice = flight.media
	}
	if sent.StartPhase() != "" {
		r.startPhase(sent.SessionID, sent.StartPhase())
	}
	s.TurnErrorCode, s.TurnError, s.TurnErrorKind = "", "", ""
	err := r.persistLocked(s)
	if err != nil {
		// Keep the reservation visible to interrupt and input observers.
		r.sessions[s.SessionID] = s
	}
	r.mu.Unlock()
	if err != nil {
		r.cfg.Logf("agy: save input reservation: %v", err)
	}
	r.publish()
	return true
}

func (r *Runtime) startPhase(id, phase string) {
	if r.peer != nil {
		_ = r.peer.Notify(proto.EventStartPhase, proto.StartPhaseEvent{SessionID: id, Phase: phase})
	}
}

func (r *Runtime) inputOutcome(id string, c *turnCursor, cancelled bool) {
	if c.DispatchID != "" && r.peer != nil {
		_ = r.peer.Notify(assistantwire.SegmentInputOutcome, assistantwire.InputOutcome{Session: id, Client: c.ClientMessage, Dispatch: c.DispatchID, Cancelled: cancelled})
	}
}
