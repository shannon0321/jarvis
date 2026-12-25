package terminal

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/screen"
)

// ReadApproval reads the approval a blocked Codex shows, or nil. The 0.153 transcript pager (Ctrl+T) hides a dialog
// that came while it was open, though Codex waits on it: the pager is read-only, so it is closed ("q", its own key)
// to show the dialog. read says whether the screen was read (no approval on a screen read is the dialog gone; a failed
// read or a pager left open says nothing).
func (t Terminal) ReadApproval(ctx context.Context, pane string, cards *Cards, closingPager func(string)) (d *screen.CodexApprovalDialog, read bool) {
	rctx, cancel := t.clock.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	s, err := t.pane.Screen(rctx, pane)
	if err != nil {
		return nil, false
	}
	if s.View == screen.CodexTranscript {
		if !cards.ReservePagerDismissal(pane, t.clock.Now()) {
			return nil, false
		}
		closingPager(pane)
		if t.pane.Keys(rctx, pane, "q") != nil {
			return nil, false
		}
		t.clock.Sleep(t.step)
		if s, err = t.pane.Screen(rctx, pane); err != nil {
			return nil, false
		}
		if s.View == screen.CodexTranscript {
			return nil, false // still the pager: what is under it is not known
		}
	}
	return s.Approval, true
}

// ConfirmAnswer waits for the rollout to close its question or for Codex to queue the reply.
func (t Terminal) ConfirmAnswer(ctx context.Context, pane string, acceptQueued bool, stillOpen func() bool) error {
	for deadline := t.clock.Now().Add(t.confirm); t.clock.Now().Before(deadline); {
		t.clock.Sleep(t.poll)
		if !stillOpen() {
			return nil
		}
		if acceptQueued {
			if s, err := t.pane.Screen(ctx, pane); err == nil && queuedReply(s) {
				return nil
			}
		}
	}
	return t.uncertain(fmt.Errorf("按了回车，但 %d 秒内 Codex 的会话记录里还没有这个回答：在电脑上看看", int(t.confirm.Seconds())))
}

// queuedReply: Codex queued the reply ("Queued follow-up inputs", sent when the current step ends) rather than
// sending it at once; it is in Codex's hands.
func queuedReply(s screen.CodexScreen) bool {
	for _, q := range s.Queued {
		if strings.Contains(q, "send_user_message_question_reply") {
			return true
		}
	}
	return false
}
