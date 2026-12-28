// Package usagelimit reads a subscription's usage limit off a session's turn error: whether a turn waits for the
// limit's reset, and when the wait is over.
package usagelimit

import (
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/transcript"
)

// Subscription usage limits (#1710): a turn a subscription's 5-hour or
// weekly limit refused is no failure to report and nothing for the user to fix. It waits for the reset; the CLI goes
// on by itself when it said so (typing into it would cancel that), otherwise the manager continues it a minute or so
// after the reset (assistant agents_work_act.go). Gateway quota errors with an explicit UTC reset use the same wait.
// Other gateway/API-key errors keep their existing handling.

const (
	// ResumeGrace: how long past its reset a usage-limit wait still counts as one: the CLI resumes, or the manager
	// continues, within it.
	ResumeGrace = 10 * time.Minute
)

// Decorate completes what the session list says of a usage limit (sess decorated with its turn error): Claude
// Code's own line for one counts as one when the node did not say (an older node, an older Claude Code). A reset the
// node did not name is read off the error's words. Known gateway quota/capacity wording also completes older nodes
// that did not classify it. A kind the node gave stands. Other kinds carry no usage-limit metadata.
func Decorate(sess *proto.Session) {
	if sess.TurnErrorKind == "" {
		if kind, _ := transcript.GatewayErrorKind(sess.TurnError, sess.UpdatedAt); kind != "" {
			sess.TurnErrorKind = kind
		} else if transcript.UsageLimitText(sess.TurnError) {
			sess.TurnErrorKind = proto.TurnErrorUsageLimit
		}
	}
	if sess.TurnError == "" || sess.TurnErrorKind != proto.TurnErrorUsageLimit {
		sess.TurnErrorResetsAt, sess.TurnErrorResumes, sess.TurnErrorAfterWork = nil, false, false
		return
	}
	if sess.TurnErrorResetsAt == nil {
		if t, ok := transcript.UsageLimitReset(sess.TurnError, sess.UpdatedAt); ok {
			sess.TurnErrorResetsAt = &t
		}
	}
}

// Reset is when the usage limit that ended sess's turn resets: sess (decorated) stopped on a subscription's
// usage limit whose reset is known.
func Reset(sess proto.Session) (time.Time, bool) {
	if sess.TurnErrorKind != proto.TurnErrorUsageLimit || sess.TurnErrorResetsAt == nil || sess.TurnError == "" {
		return time.Time{}, false
	}
	return *sess.TurnErrorResetsAt, true
}

// Waiting: sess stopped on a usage limit and waits it out — its reset is known and not long past: its task
// is not interrupted for the user to continue (a "Continue" before the reset is refused at once).
func Waiting(sess proto.Session, now time.Time) bool {
	reset, ok := Reset(sess)
	return ok && now.Before(reset.Add(ResumeGrace))
}

// TakenUp: sess waits out its usage limit (Waiting) and something goes on with it after the reset:
// its CLI said it would (TurnErrorResumes), or the manager is to continue it or has asked the user (its work's wake or
// card); a CLI that said so goes on even when the reset is not known. Its turn is not told as finished or interrupted
// meanwhile (no push, no task receipt): it goes on. One nothing takes up (the switches off, a CLI that does not
// resume) is told as it ends, as a usage limit the user goes on from.
func TakenUp(sess proto.Session, now time.Time) bool {
	if sess.TurnError != "" && sess.TurnErrorKind == proto.TurnErrorUsageLimit && sess.TurnErrorResumes {
		reset, ok := Reset(sess)
		return !ok || now.Before(reset.Add(ResumeGrace)) // its CLI goes on, whenever the reset is
	}
	if !Waiting(sess, now) {
		return false
	}
	w := sess.Work
	return w != nil && w.ResetsAt != nil && (w.WakeAt != nil || w.InteractionID != "")
}

// LookAgain is when a usage-limit wait sess's CLI or the manager takes up is looked at again for its task's
// receipt: once it is over (ResumeGrace past the reset), or, with no reset known, a five-hour window later.
func LookAgain(sess proto.Session, now time.Time) time.Time {
	if reset, ok := Reset(sess); ok {
		return reset.Add(ResumeGrace)
	}
	return now.Add(5*time.Hour + ResumeGrace)
}
