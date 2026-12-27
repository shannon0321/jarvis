package supervision

import (
	"cmp"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/textfmt"
	"github.com/shannon0321/jarvis/server/internal/todorecord"
)

// The run summaries of a supervisor's effects that no review or escalation records.
const (
	// NoEffect: the run changed nothing on the to-do that the ledger can see.
	NoEffect = "no_effect"
	// EffectWorkerMessage names the worker reached (To). Only an answer has a Detail.
	EffectWorkerMessage = "worker_message"
	// EffectScheduledCheck: the supervisor armed the to-do's next check (also a parked review's summary).
	EffectScheduledCheck = "scheduled_check"
	// EffectQuestion: the supervisor put a question to the owner or the conversation above (also an escalation's kind).
	EffectQuestion = "question"
)

type RunSummary = todorecord.RunSummary

func Answer(by, to, detail string, at time.Time) WorkerAnswer {
	return WorkerAnswer{At: at, By: by, RunSummary: RunSummary{Action: EffectWorkerMessage, To: to, Detail: sentence(detail)}}
}

// RunEffect is one effect a supervisor had on a to-do while its run went on, noted where the tool call was handled.
type RunEffect struct {
	RunSummary
	At time.Time
}

// Summarize uses the observed turn boundary and the source of the persisted action. Main's reviews use its
// conversation id; leader actions use machine/session. A review or escalation in the run wins over the run's other
// effects on todo. An answer stands ahead of a nudge or the next scheduled check.
func (u RunUpdate) Summarize(todo string, reviews []TaskReview, escalation *Escalation, answers ...WorkerAnswer) RunSummary {
	_, conversation, _ := strings.Cut(u.Source, "/")
	summary := RunSummary{Action: NoEffect}
	var latest time.Time
	set := func(at time.Time, actor string, did RunSummary) {
		if actor != "" && (actor == u.Source || actor == conversation) && !at.Before(u.Run.At) && at.Before(u.EndedAt) && at.After(latest) {
			latest, summary = at, did
			if did.Action != EffectWorkerMessage {
				summary.Detail = textfmt.Clip(textfmt.OneLine(did.Detail), 200)
			}
		}
	}
	for _, review := range reviews {
		action := review.Verdict
		if action == "parked" && !review.Until.IsZero() {
			action = EffectScheduledCheck
		}
		set(review.At, review.Reviewer, RunSummary{Action: action, Detail: cmp.Or(review.Note, review.Reason)})
	}
	if e := escalation; e != nil {
		set(e.At, e.From, RunSummary{Action: e.Kind, Detail: e.Text})
	}
	if summary.Action != NoEffect {
		return summary
	}
	for _, a := range answers {
		set(a.At, a.By, a.RunSummary)
	}
	if summary.Action != NoEffect {
		return summary
	}
	for _, e := range u.Effects[todo] {
		set(e.At, u.Source, e.RunSummary)
	}
	return summary
}
