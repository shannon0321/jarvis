package agyruntime

import (
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/node/harness/agy/agyruntime/acp"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// The CLI also works on its own: a timer it armed fires, a command it left in the background ends, another
// conversation writes to it. That work is a turn of the session like any other (turn.woke): it has a phase and calls
// that run, and its row says that no message started it (Session.WokeByTask). It has no prompt, so no reply ends it:
// the usage of its last model step does, once nothing runs in front of the agent and it stays quiet (releaseWake), and
// silence does when that usage never comes (silentWake). A message sent meanwhile takes the work into its own turn
// (prompt).

// wakeSilence ends such a turn once nothing of it has arrived for this long and nothing runs in front of the agent.
const wakeSilence = 10 * time.Minute

// wakeThinking is such a turn's quiet after a step that wrote no words: a step that calls a tool does so at once, and
// agy goes on seconds later (5 s seen) from one that only thought.
const wakeThinking = 10 * time.Second

// wakeLocked is the turn the CLI is at on its own on server n: the open one, or a new one that update u begins
// (opened), else nil. Work begins with what the model writes or calls, or with the end of a call that ran behind the
// agent; after a Stop, what the CLI still says belongs to the work that was stopped. r.mu is held.
func (r *Runtime) wakeLocked(id string, n *native, u acp.SessionUpdate) (t *turn, opened bool) {
	if t = r.wakes[id]; t != nil {
		if t.n != n {
			return nil, false
		}
		return t, false
	}
	// Only the session's own server begins work, never one released or replaced that still says something.
	if r.natives[id] != n || r.stopped[id] || r.sessions[id].ActiveTurn != nil {
		return nil, false
	}
	switch u.Kind {
	case acp.UpdateAgentChunk, acp.UpdateThoughtChunk:
	case acp.UpdateToolCall:
		if childConversation(u.ToolCallID) != "" {
			return nil, false // a subagent's own work: the row lists the subagent as running
		}
	case acp.UpdateToolCallUpdate:
		if u.Status != acp.ToolCompleted && u.Status != acp.ToolFailed || !r.liveLocked(id).behind(u.ToolCallID) {
			return nil, false
		}
	default:
		return nil, false
	}
	t = newTurn(n, nil)
	t.woke = true
	t.silent = time.AfterFunc(wakeSilence, func() { r.silentWake(id, t) })
	r.wakes[id] = t
	return t, true
}

// releaseWake ends a turn of the CLI's own that stayed quiet after the usage of its last model step, or after a
// failure it reports as reply text: no call runs in front of the agent, no subagent works and no card is open.
func (r *Runtime) releaseWake(id string, t *turn) {
	r.mu.Lock()
	if r.wakes[id] != t || t.quiet == nil {
		r.mu.Unlock()
		return
	}
	t.quiet = nil
	work := r.liveLocked(id)
	if t.generation != usageReported && !t.holding || work.runsInFront(t.calls) || len(work.children) != 0 || r.hasPendingInteractionLocked(id) {
		r.mu.Unlock()
		return
	}
	after := r.endWakeLocked(id, false, nil)
	r.mu.Unlock()
	after()
}

// silentWake ends a turn of the CLI's own that has said nothing for wakeSilence while nothing runs in front of the
// agent: the usage that would have ended it never came.
func (r *Runtime) silentWake(id string, t *turn) {
	r.mu.Lock()
	if r.wakes[id] != t {
		r.mu.Unlock()
		return
	}
	if r.liveLocked(id).runsInFront(t.calls) || r.hasPendingInteractionLocked(id) {
		t.silent.Reset(wakeSilence)
		r.mu.Unlock()
		return
	}
	after := r.endWakeLocked(id, false, nil)
	r.mu.Unlock()
	r.cfg.Logf("agy: %s: ended the turn the CLI started, which said nothing for %s", id, wakeSilence)
	after()
}

// endWakeLocked ends the turn the CLI is at on its own: its subagents are done and the commands it left running go on
// in the background, or both are stopped (cancelled), and the session is idle. failure: the model service failed it,
// or its server ended under it, as finishTurn says of a prompt's turn. The result runs once r.mu is free.
func (r *Runtime) endWakeLocked(id string, cancelled bool, failure *turnFailure) (after func()) {
	t := r.wakes[id]
	if t == nil {
		return func() {}
	}
	r.dropWakeLocked(id)
	now := time.Now().UTC()
	current := r.sessions[id]
	work := r.liveLocked(id)
	if work.settle(now, cancelled) {
		r.applyWorkLocked(&current, work)
	}
	if current.ActiveTurn == nil {
		if running(current) {
			current.Status = proto.StatusIdle
		}
		current.Activity, current.ActivityAt = "", nil
		current.SetTurnPhase("", "")
	}
	if failure == nil && !cancelled && t.holding && t.generation != usageReported {
		text := strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(t.warning.String()), "⚠"))
		f := classifyTurnFailure(firstDiagnosticLine(text), sanitizeDiagnosticLines(text))
		failure = &f
	}
	if failure != nil {
		current.TurnErrorCode, current.TurnErrorKind, current.TurnError = failure.Code, failure.Kind, failure.Message
	}
	current.UpdatedAt = now
	if err := r.persistLocked(current); err != nil {
		r.cfg.Logf("agy: save the end of the CLI's own turn: %v", err)
		r.sessions[id] = current
	}
	return func() {
		r.closeTurnInteractions(id)
		r.publish()
		if r.cfg.OnTurnCompleted != nil && !cancelled && (failure == nil || failure.Kind == proto.TurnErrorUsageLimit) {
			r.cfg.OnTurnCompleted(r.ctx, current.Launcher)
		}
	}
}

// answeredWakeLocked ends the turn the CLI is at on its own when it answers a prompt whose turn was released: it held
// that prompt open for all it still ran, so all of it is over. A newer prompt of the server holds that instead, and a
// connection that closed is watchNative's to settle.
func (r *Runtime) answeredWakeLocked(id string, t *turn, resp acp.PromptResponse, err error) (after func()) {
	w := r.wakes[id]
	if w == nil || w.n != t.n || errors.Is(err, acp.ErrClosed) || slices.ContainsFunc(r.turns[id], func(other *turn) bool { return other.n == t.n }) {
		return func() {}
	}
	var failure *turnFailure
	if err != nil {
		f := classifyTurnFailure(firstDiagnosticLine(err.Error()), sanitizeDiagnosticLines(err.Error()))
		failure = &f
	}
	return r.endWakeLocked(id, resp.StopReason == acp.StopCancelled, failure)
}

// resumeWakeLocked gives the work a refused prompt's turn had taken over back to the turn of the CLI's own, which
// goes on: the CLI did not take the message. s is the session's row with that input retired.
func (r *Runtime) resumeWakeLocked(s *row, refused *turn) {
	wake := refused.took
	wake.calls, wake.generation = refused.calls, refused.generation
	wake.silent.Reset(wakeSilence)
	r.wakes[s.SessionID] = wake
	s.Status, s.WokeByTask = proto.StatusWorking, true
	phase := proto.TurnPhaseThinking
	if len(wake.calls) != 0 {
		phase = proto.TurnPhaseExecuting
	}
	s.SetTurnPhase(phase, "")
}

// dropWakeLocked forgets the turn of the CLI's own without ending it: a prompt takes it over, or its server went.
func (r *Runtime) dropWakeLocked(id string) {
	t := r.wakes[id]
	if t == nil {
		return
	}
	if t.quiet != nil {
		t.quiet.Stop()
		t.quiet = nil
	}
	t.silent.Stop()
	delete(r.wakes, id)
}
