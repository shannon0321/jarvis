package hub

import (
	"github.com/shannon0321/jarvis/server/internal/i18n"
)

// grade applies the grading policy to a push. heldReason is "" when the push may go out, else why the grading filter
// held it (push_grading.go): a caller that answers the model (the assistant's notify_user) tells it the notice reached
// the briefing instead of a device.
func (p *Pusher) grade(manager string, policy pushPolicy, _ localized) (heldReason string) {
	if p == nil {
		return ""
	}
	if p.pushGradingOn() { // off: nothing below runs and the push goes exactly as before
		policy.manager = manager
		if allow, reason := p.applyPushGrading(policy); !allow {
			return reason
		}
	}
	p.gradingMu.Lock()
	p.gradingAllowed++
	p.gradingMu.Unlock()
	return ""
}

// localized builds a push (or WebSocket notification) in a language.
type localized func(i18n.Lang) map[string]any
