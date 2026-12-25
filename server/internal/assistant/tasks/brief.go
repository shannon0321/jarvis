package tasks

import (
	"slices"
	"time"

	"github.com/shannon0321/jarvis/server/internal/todorecord"
)

// Automatic estimates are attached only to a task_plan dispatch, never to manual Agent work (#11685).
const (
	DefaultTaskEstimateMinutes = 60
	BriefEstimateSystemDefault = "system_default"
	BriefEstimateOverride      = "override"
)

// Kinds of brief log entries.
const (
	BriefEventScope       = "scope"
	BriefEventEstimate    = "estimate"
	BriefEventOverdue     = "overdue"
	BriefEventDispatch    = "dispatch"
	BriefEventCompletion  = "completion"
	BriefEventEstimateDue = "estimate_due"
	// BriefEventSupervision: what a supervisor Agent did about the to-do without anyone above being told (superviseNote).
	BriefEventSupervision = "supervision"
)

// BriefTimeline reads the task criteria and clocks from the recorded events.
type BriefTimeline struct {
	CreatedAt        time.Time
	DoneWhen         []string
	ExpectMinutes    int
	EstimateSource   string
	EstimateEvidence *todorecord.TaskEstimateEvidence
	Events           []todorecord.BriefEvent
}

// ---- what is in effect ----

// criteria are the brief's done_when as its scope changes left them.
func (tb BriefTimeline) criteria() []string {
	out := tb.DoneWhen
	for i := range tb.Events {
		e := tb.Events[i]
		if e.Kind == BriefEventScope && e.DoneWhen != nil {
			out = e.DoneWhen
		}
	}
	return slices.Clone(out)
}

// RestartsClock: a scope change or an estimate set by someone starts the overdue clock again; an automatic extension
// (Auto) does not, and does not count as a scope change.
func RestartsClock(e todorecord.BriefEvent) bool {
	return (e.Kind == BriefEventScope || e.Kind == BriefEventEstimate) && !e.Auto
}

func updatesEstimate(e todorecord.BriefEvent) bool {
	return e.Kind == BriefEventDispatch || (e.Kind == BriefEventScope || e.Kind == BriefEventEstimate) && e.ExpectMinutes > 0
}

// expect is the brief's expect_minutes as its dispatches and scope changes left it; with manual, without the
// automatic extensions (the overdue clock's estimate).
func (tb BriefTimeline) expect(manual ...bool) int {
	out := tb.ExpectMinutes
	for i := range tb.Events {
		e := tb.Events[i]
		if updatesEstimate(e) && e.ExpectMinutes > 0 && !(e.Auto && len(manual) > 0) {
			out = e.ExpectMinutes
		}
	}
	return out
}

// EstimateState is the automatic review clock as task_plan dispatches and actual estimate revisions left it. A
// criteria-only scope change deliberately does not restart this clock; it still restarts the older overdue clock.
func (tb BriefTimeline) EstimateState() (expect int, source string, clock time.Time) {
	source, clock = tb.EstimateSource, tb.CreatedAt
	for i := range tb.Events {
		e := tb.Events[i]
		if !updatesEstimate(e) {
			continue
		}
		if !e.Auto {
			clock = e.At
		}
		if e.EstimateSource != "" {
			source = e.EstimateSource
		}
	}
	return tb.expect(), source, clock
}

// estimateEvidence is the evidence of the active dispatch estimate. A scope
// change can replace the estimate without inheriting its old samples.
func (tb BriefTimeline) estimateEvidence() *todorecord.TaskEstimateEvidence {
	evidence := tb.EstimateEvidence
	for i := range tb.Events {
		event := tb.Events[i]
		if updatesEstimate(event) && !event.Auto {
			evidence = event.EstimateEvidence
		}
	}
	if evidence != nil {
		copy := *evidence
		return &copy
	}
	return nil
}

// autoExtensions is how many automatic extensions the estimate has had since a supervisor or the owner last set it.
func (tb BriefTimeline) autoExtensions() (n int) {
	for i := range tb.Events {
		e := tb.Events[i]
		switch {
		case e.Auto:
			n++
		case updatesEstimate(e):
			n = 0
		}
	}
	return n
}

// estimateDueToldAt is when a supervision message carried the current estimate_due, nil before that or after a new
// dispatch / estimate revision. The event is written only after delivery or durable queue admission.
func (tb BriefTimeline) estimateDueToldAt() *time.Time {
	var told *time.Time
	for i := range tb.Events {
		e := tb.Events[i]
		if updatesEstimate(e) {
			told = nil
			continue
		}
		if e.Kind == BriefEventEstimateDue {
			at := e.At
			told = &at
		}
	}
	return told
}

// roundFor names the current task_plan round on t. A manual reopen starts a new measurement from ReopenedAt;
// a task_plan dispatch has a later dispatch event and therefore already has a new round.
func (tb BriefTimeline) RoundFor(todoID string, reopenedAt *time.Time) (id string, start time.Time, ok bool) {
	for i := len(tb.Events) - 1; i >= 0; i-- {
		e := tb.Events[i]
		if e.Kind != BriefEventDispatch || e.Todo != todoID || e.RoundID == "" {
			continue
		}
		id, start = e.RoundID, e.At
		break
	}
	if id == "" {
		return "", time.Time{}, false
	}
	if reopenedAt != nil && reopenedAt.After(start) {
		start = reopenedAt.UTC()
		id += "@reopened:" + start.Format(time.RFC3339Nano)
	}
	return id, start, true
}

// CompletionFor is this round's first active completion report, nil when it has none.
func (tb BriefTimeline) CompletionFor(roundID, todoID string) *todorecord.BriefEvent {
	for i := len(tb.Events) - 1; i >= 0; i-- {
		e := tb.Events[i]
		if e.Kind == BriefEventCompletion && e.RoundID == roundID && e.Todo == todoID {
			return &tb.Events[i]
		}
	}
	return nil
}

// latestCompletion is the brief's newest active completion report, used only as a summary; every round remains in Log.
func (tb BriefTimeline) latestCompletion() *todorecord.BriefEvent {
	for i := len(tb.Events) - 1; i >= 0; i-- {
		if e := tb.Events[i]; e.Kind == BriefEventCompletion {
			return &e
		}
	}
	return nil
}

// clockAt is when the brief's clock last started: when the work was handed out, or its latest scope change.
func (tb BriefTimeline) clockAt() time.Time {
	at := tb.CreatedAt
	for i := range tb.Events {
		e := tb.Events[i]
		if RestartsClock(e) {
			at = e.At
		}
	}
	return at
}

// briefClockMin is the least time a brief's clock runs, whatever its task should take.
const briefClockMin = 24 * time.Hour

// dueAt is when the clock runs out: three times what the work should take after it started, and at least a day.
func (tb BriefTimeline) dueAt() time.Time {
	return tb.clockAt().Add(max(time.Duration(tb.expect(true))*3*time.Minute, briefClockMin))
}

// overdueAt is when the supervisor was told the clock ran out, nil when it was not for the clock running now: a
// scope change logged after the mark started another clock.
func (tb BriefTimeline) overdueAt() *time.Time {
	for i := len(tb.Events) - 1; i >= 0; i-- {
		switch e := tb.Events[i]; {
		case RestartsClock(e):
			return nil
		case e.Kind == BriefEventOverdue:
			at := e.At
			return &at
		}
	}
	return nil
}

func (tb BriefTimeline) View() todorecord.TaskBrief {
	expect, source, clock := tb.EstimateState()
	v := todorecord.TaskBrief{Criteria: tb.criteria(), ExpectNow: expect,
		EstimateSourceNow: source, EstimateEvidenceNow: tb.estimateEvidence(), ClockAt: tb.clockAt(), DueAt: tb.dueAt(), Overdue: tb.overdueAt()}
	if source != "" && v.ExpectNow > 0 {
		v.EstimateClockAt, v.EstimateDueAt = clock, clock.Add(time.Duration(v.ExpectNow)*time.Minute)
		v.EstimateDueToldAt, v.EstimateAutoExtended = tb.estimateDueToldAt(), tb.autoExtensions()
	}
	if c := tb.latestCompletion(); c != nil {
		at := c.At
		v.ActualMinutes, v.CompletionReported = c.ActualMinutes, &at
	}
	if v.Criteria == nil {
		v.Criteria = []string{}
	}
	return v
}
