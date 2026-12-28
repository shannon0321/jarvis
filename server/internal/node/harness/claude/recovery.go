package claude

import (
	"context"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/assetrecovery"
)

type recoveryState struct {
	tracker assetrecovery.Tracker
	unsafe  bool
}

// recoverRejected runs on a terminal error with the session locked. A CLI has
// no rollback receipt, so only a text turn without tool activity can be
// resubmitted. Keep the logical session and replace the native conversation.
func (d *decoder) recoverRejected(e *envelope) bool {
	s := d.s
	decision := s.recovery.tracker.EvaluateFailure(d.w.matcher, e.Result, strings.Join(e.Errors, "\n"))
	if !decision.Matched {
		return false
	}
	e.Result, e.Errors = "restricted_asset", nil
	if !decision.Retry || len(decision.Entities) == 0 || s.recovery.unsafe || s.liveTurn.NativeInputID == "" || len(s.order) > 0 || len(d.w.cards) > 0 || len(s.row.Background) > 0 || !s.op.TryLock() {
		return false
	}
	defer s.op.Unlock()
	l := s.launch
	l.NativeID, l.ResumeID, l.ResumeAt, l.Fork = uuid(), "", "", false
	retry := input{id: uuid(), text: s.recovery.tracker.BuildRetryPrompt(true, decision.Entities)}
	turn := s.turn
	s.mu.Unlock()
	replacement, err := d.launch(d.ctx, l, true)
	s.mu.Lock()
	if err != nil {
		return false
	}
	if s.worker != d.w || s.turn != turn || s.interruption != nil || d.ctx.Err() != nil {
		s.mu.Unlock()
		replacement.stop()
		go d.follow(nil, replacement)
		s.mu.Lock()
		return true
	}
	s.launch, s.worker, s.native, s.pending = l, replacement, false, nil
	s.recovery.tracker.NoteTurnStarted()
	s.startReading()
	s.row.ContextTokens = 0
	d.append(s, "", "", assetrecovery.NoticeItem(d.cfg.Clock.Now(), "claude", assetrecovery.StrategyCleanThread, decision.Attempt, decision.MaxRetries, len(decision.Entities)))
	rec := s.record()
	s.mu.Unlock()
	d.w.stop()
	go d.follow(s, replacement)
	if err := d.keep(rec); err != nil {
		replacement.stop()
	} else if w, err := d.ready(d.ctx, s); err == nil {
		ctx, cancel := context.WithTimeout(d.ctx, d.cfg.ControlTimeout)
		if w.write(ctx, retry.message()) != nil {
			w.stop()
		}
		cancel()
	}
	s.mu.Lock()
	return true
}
