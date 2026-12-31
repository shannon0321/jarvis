package agyruntime

import (
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/node/harness"
	"github.com/shannon0321/jarvis/server/internal/node/harness/agy/agyruntime/acp"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// A wake is a turn without an input cursor. A detached result starts it
// before the CLI writes or calls anything. It ends with its last model step,
// cancellation, or a fault if the server never follows up.

// wakeSilence ends such a turn once nothing of it has arrived for this long and nothing runs in front of the agent.
const wakeSilence = 10 * time.Minute

// wakeThinking is such a turn's quiet after a step that wrote no words: a step that calls a tool does so at once, and
// agy goes on seconds later (5 s seen) from one that only thought.
const wakeThinking = 10 * time.Second

// wakeLocked keeps a detached result on its server across the prompt boundary.
// A prompt can still be settling when the result arrives. The first model step
// consumes it, in that prompt, a new owner's prompt, or the wake itself.
func (r *Runtime) wakeLocked(s *row, n *native, prompt *turn, result *liveCall, planner bool) *turn {
	id := s.SessionID
	if r.natives[id] != n || r.stopped[id] {
		return prompt
	}
	w := r.wakes[id]
	if prompt != nil && planner {
		r.dropWakeLocked(id)
		return prompt
	}
	if w == nil {
		if result == nil && (!planner || s.ActiveTurn != nil) {
			return prompt
		}
		w = newTurn(n, nil)
		w.silent = time.AfterFunc(wakeSilence, func() { r.silentWake(id, w) })
		r.wakes[id] = w
		if s.ActiveTurn == nil {
			harness.BeginTurn((*proto.Session)(&s.sessionRow))
			s.WokeByTask, s.TurnErrorCode, s.TurnError, s.TurnErrorKind = true, "", "", ""
		}
	} else if result != nil || planner || w.generation != awaitingPlanner {
		w.silent.Reset(wakeSilence)
	}
	if result != nil {
		w.generation = awaitingPlanner
		// Results can coalesce. A call from an earlier input cannot
		// replace the active prompt's claim on this wake.
		if result.owner == s.ActiveTurn {
			w.source = result.owner
		}
	} else if planner && w.generation == awaitingPlanner {
		w.generation, w.source = awaitingUsage, nil
	}
	if prompt != nil {
		return prompt
	}
	return w
}

// wakeDoneLocked requires evidence from the wake's own model step. The
// CLI can answer a held prompt before its last text has a usage report.
func (r *Runtime) wakeDoneLocked(id string, w *turn) bool {
	work := r.liveLocked(id)
	return (w.generation == usageReported || w.open && w.generation != awaitingPlanner) &&
		!work.runsInFront(w.calls) && !r.hasPendingInteractionLocked(id)
}

// releaseWake ends a turn of the CLI's own that stayed quiet after the usage of its last model step, or after a
// failure it reports as reply text: no call runs in front of the agent and no card is open.
func (r *Runtime) releaseWake(id string, t *turn) {
	r.mu.Lock()
	if r.wakes[id] != t || t.quiet == nil {
		r.mu.Unlock()
		return
	}
	t.quiet = nil
	if !r.wakeDoneLocked(id, t) {
		r.mu.Unlock()
		return
	}
	after := r.endWakeLocked(id, false, nil)
	r.mu.Unlock()
	after()
}

// silentWake distinguishes a missing usage report from a result the model
// never acted on. Only the latter leaves an unobserved turn.
func (r *Runtime) silentWake(id string, t *turn) {
	r.mu.Lock()
	if r.wakes[id] != t {
		r.mu.Unlock()
		return
	}
	// Only the input that launched the detached work shares its timeout.
	var held *turn
	if p := r.activePromptLocked(id, t.n); p != nil && p.cursor == t.source {
		held = p
	}
	work := r.liveLocked(id)
	if work.runsInFront(t.calls) || r.hasPendingInteractionLocked(id) ||
		held != nil && (work.runsInFront(held.calls) || len(work.children) != 0) {
		t.silent.Reset(wakeSilence)
		r.mu.Unlock()
		return
	}
	var failure *turnFailure
	if t.generation == awaitingPlanner {
		failure = unobservedTurn()
	}
	if held != nil {
		held.closed = true
	}
	after := r.endWakeLocked(id, false, failure)
	r.mu.Unlock()
	r.cfg.Logf("agy: %s: ended the turn the CLI started, which said nothing for %s", id, wakeSilence)
	if held != nil {
		r.finishTurn(id, held, acp.PromptResponse{StopReason: agyEngine.Lifecycle.FinishSignal}, nil)
		return
	}
	after()
}

// Quiet ends the wake alone. Only a native terminal can retire its children.
func (r *Runtime) endWakeLocked(id string, cancelled bool, failure *turnFailure) (after func()) {
	t := r.wakes[id]
	if t == nil {
		return func() {}
	}
	r.dropWakeLocked(id)
	now := time.Now().UTC()
	current := r.sessions[id]
	if cancelled || current.ActiveTurn == nil {
		if work := r.liveLocked(id); work.settle(now, cancelled) {
			r.applyWorkLocked(&current, work)
		}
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
		if current.ActiveTurn == nil {
			r.closeTurnInteractions(id)
		}
		r.publish()
		if r.cfg.OnTurnCompleted != nil && !cancelled && (failure == nil || failure.Kind == proto.TurnErrorUsageLimit) {
			r.cfg.OnTurnCompleted(r.ctx, current.Launcher)
		}
	}
}

// A held prompt can outlive its foreground turn and any number of wakes.
// Its native end retires the children unless a newer prompt owns them.
func (r *Runtime) heldPromptResultLocked(id string, t *turn, resp acp.PromptResponse, err error) (after func()) {
	if r.natives[id] != t.n || t.n.held.cursor != t.cursor {
		return func() {}
	}
	cancelled := resp.StopReason == acp.StopCancelled
	t.n.held = heldPrompt{}
	if !cancelled && err == nil && r.activePromptLocked(id, t.n) != nil {
		t.n.held.children = r.liveLocked(id).childIDs()
		return func() {}
	}
	var failure *turnFailure
	if err != nil {
		f := classifyTurnFailure(firstDiagnosticLine(err.Error()), sanitizeDiagnosticLines(err.Error()))
		failure = &f
	}
	w := r.wakes[id]
	if w != nil && (cancelled || failure != nil && w.generation != awaitingPlanner) {
		return r.endWakeLocked(id, true, failure)
	}
	changed := r.settleServerWorkLocked(id, cancelled, failure)
	if w != nil && r.wakeDoneLocked(id, w) {
		return r.endWakeLocked(id, false, failure)
	}
	if changed {
		return r.publish
	}
	return func() {}
}

func (s *row) showWake(wake *turn) {
	s.Status, s.WokeByTask = proto.StatusWorking, true
	s.TurnInterrupted = false
	phase := proto.TurnPhaseThinking
	if wake.open {
		phase = proto.TurnPhaseResponding
	} else if len(wake.calls) != 0 {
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
