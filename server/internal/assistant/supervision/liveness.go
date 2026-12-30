package supervision

import (
	"maps"
	"time"

	"github.com/shannon0321/jarvis/server/internal/todorecord"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

const (
	// DefaultLivenessStep is the silent deferral step when ExpectMinutes is unset.
	DefaultLivenessStep = 20 * time.Minute
	// MinLivenessStep and MaxLivenessStep bound the ExpectMinutes-scaled deferral step.
	MinLivenessStep = 10 * time.Minute
	MaxLivenessStep = 30 * time.Minute
	// LivenessStaleAfter is the maximum age of a worker's latest real event (a transcript write or a tool call's start,
	// listed by its online computer) for the control plane to count it healthy: a running row alone proves nothing.
	LivenessStaleAfter = 5 * time.Minute
	// SilentDeferCap is how long the control plane keeps a due check from the supervisor of a worker it sees progressing,
	// from the first deferral after the supervisor's last look. A stall or a fault wakes the supervisor at once whatever
	// the cap, so a check of a healthy worker has nothing to say before it.
	SilentDeferCap = 2 * time.Hour
)

type LivenessSample = todorecord.LivenessSample

type LivenessState = todorecord.LivenessState

// LivenessInput carries all deterministic facts needed to evaluate a due check_due timer.
type LivenessInput struct {
	Now           time.Time
	CheckArmedAt  time.Time
	ExpectMinutes int
	NextCheckAt   time.Time
	// Parked: the supervisor parked the task explicitly. Only a start awaiting prerequisites may move its time on;
	// a healthy-looking worker never does.
	Parked         bool
	ExpectedAgents int
	Sessions       []proto.Session
	Previous       *LivenessState
	// AwaitingPrerequisites: no worker Agent works on the task yet because its start waits for open after
	// prerequisites (WaitsForPrerequisites).
	AwaitingPrerequisites bool
}

// LivenessDecision is the deterministic control-plane verdict for a due check_due timer.
type LivenessDecision struct {
	Defer       bool
	Reason      string
	NextCheckAt time.Time
	NextState   *LivenessState
}

// CheckDueEligible reports whether a due check_due timer may enter deterministic liveness evaluation.
func CheckDueEligible(done, cancelled bool, nextCheck *time.Time, state string, park *TaskReview, dateKind string, now time.Time) bool {
	if done || cancelled || nextCheck == nil || nextCheck.After(now) {
		return false
	}
	if state != "" && state != "rework" && state != "parked" {
		return false
	}
	return park == nil || DatePark(park, dateKind)
}

// DatePark reports whether parking park waits for nothing but its time (dateKind): no evidence, no hand-off.
func DatePark(park *TaskReview, dateKind string) bool {
	return park != nil && park.WaitingOn == dateKind && park.Evidence == nil && park.Handoff == nil
}

// ApplyDefer commits a liveness deferral to a supervision ledger if its NextCheckAt still matches wantDue. A park's time
// moves with it only while its start awaits prerequisites: an explicit park is never put off for a worker's sake.
func ApplyDefer(nextCheck **time.Time, liveness **LivenessState, park *TaskReview, dateKind string, wantDue time.Time, decision LivenessDecision) bool {
	if *nextCheck == nil || !(*nextCheck).Equal(wantDue) || park != nil && decision.Reason != "awaiting_prerequisites" {
		return false
	}
	next := decision.NextCheckAt
	*nextCheck, *liveness = &next, decision.NextState
	if DatePark(park, dateKind) {
		park.Until = next
	}
	return true
}

// EvaluateLiveness decides whether a due check_due can be silently deferred by the control plane
// or must wake the supervisor immediately with zero delay.
func EvaluateLiveness(in LivenessInput) LivenessDecision {
	if in.ExpectedAgents <= 0 && in.AwaitingPrerequisites {
		// Nothing to check until the start goes ahead: the check moves FirstCheckIn on, the liveness record as it was.
		return LivenessDecision{Defer: true, Reason: "awaiting_prerequisites", NextCheckAt: in.Now.Add(FirstCheckIn).UTC(), NextState: in.Previous}
	}
	if in.Parked {
		return LivenessDecision{Reason: "explicit_park"}
	}
	if in.ExpectedAgents <= 0 || len(in.Sessions) == 0 {
		return LivenessDecision{Reason: "no_worker_session"}
	}
	if len(in.Sessions) < in.ExpectedAgents {
		return LivenessDecision{Reason: "missing_worker_session"}
	}
	for _, c := range in.Sessions {
		background := (c.Status == proto.StatusIdle || c.Status == proto.StatusDone) && c.BackgroundWorking && !c.BackgroundWaiting
		switch {
		case silentTurnRow(c):
			return LivenessDecision{Reason: "silent_turn"}
		case upstreamStallRow(c):
			return LivenessDecision{Reason: "upstream_stall"}
		case c.TurnError != "" || c.TurnErrorKind != "" || c.TurnErrorCode != "" || c.FailureReason != "":
			return LivenessDecision{Reason: "worker_error"}
		case c.ToolLoop != nil:
			return LivenessDecision{Reason: "tool_loop"}
		case c.State == proto.StateNeedsYou || c.PendingInteractions > 0 || c.AwaitsReply || c.AttentionReason != "":
			return LivenessDecision{Reason: "worker_input"}
		case c.Archived || c.Status != proto.StatusWorking && !background:
			return LivenessDecision{Reason: "worker_not_working"}
		}
	}

	now := in.Now.UTC()
	var prevDefers int
	firstDefer := now
	if in.Previous != nil {
		prevDefers = in.Previous.DeferCount
		if !in.Previous.FirstDefer.IsZero() {
			firstDefer = in.Previous.FirstDefer
		}
	}
	capAt := firstDefer.Add(SilentDeferCap)
	if !now.Before(capAt) {
		return LivenessDecision{Reason: "silent_defer_cap"}
	}

	baselineAt := in.CheckArmedAt
	if in.Previous != nil && in.Previous.CheckedAt.After(baselineAt) {
		baselineAt = in.Previous.CheckedAt
	}
	nextSamples := make(map[string]LivenessSample, len(in.Sessions))
	anyProgressed := false
	for _, c := range in.Sessions {
		key := todorecord.SessionLivenessKey(c)
		cur := todorecord.SampleOf(c)
		nextSamples[key] = cur
		if cur.ActivityAt.IsZero() || now.Sub(cur.ActivityAt) > LivenessStaleAfter {
			return LivenessDecision{Reason: "heartbeat_stale"}
		}
		prev, hadPrev := lookupLivenessSample(in.Previous, c)
		if sessionProgressed(cur, prev, hadPrev, baselineAt) {
			anyProgressed = true
		}
	}
	if !anyProgressed {
		return LivenessDecision{Reason: "seq_stalled"}
	}

	nextCheck := now.Add(livenessDeferStep(in.ExpectMinutes))
	if nextCheck.After(capAt) {
		nextCheck = capAt
	}
	next := &LivenessState{Samples: nextSamples, CheckedAt: now, DeferCount: prevDefers + 1, FirstDefer: firstDefer.UTC()}
	if in.Previous != nil {
		next.Look, next.LookAt = maps.Clone(in.Previous.Look), in.Previous.LookAt
	}
	return LivenessDecision{Defer: true, Reason: "healthy_working", NextCheckAt: nextCheck.UTC(), NextState: next}
}

func lookupLivenessSample(prev *LivenessState, c proto.Session) (LivenessSample, bool) {
	if prev == nil || len(prev.Samples) == 0 {
		return LivenessSample{}, false
	}
	if s, ok := prev.Samples[todorecord.SessionLivenessKey(c)]; ok {
		return s, true
	}
	if c.MachineID != "" {
		if s, ok := prev.Samples[c.SessionID]; ok {
			return s, true
		}
	}
	return LivenessSample{}, false
}

func sessionProgressed(cur, prev LivenessSample, hadPrev bool, baselineAt time.Time) bool {
	if hadPrev {
		if cur.Seq > 0 || prev.Seq > 0 {
			return cur.Seq > prev.Seq || cur.OutputTokens > prev.OutputTokens
		}
		if cur.OutputTokens > prev.OutputTokens {
			return true
		}
		return !cur.ActivityAt.IsZero() && cur.ActivityAt.After(prev.ActivityAt)
	}
	if !cur.ActivityAt.IsZero() && !baselineAt.IsZero() && !cur.ActivityAt.After(baselineAt) {
		return false
	}
	if cur.Seq > 0 || cur.OutputTokens > 0 {
		return true
	}
	return !cur.ActivityAt.IsZero() && !baselineAt.IsZero() && cur.ActivityAt.After(baselineAt)
}

func livenessDeferStep(expectMinutes int) time.Duration {
	if expectMinutes <= 0 {
		return DefaultLivenessStep
	}
	step := time.Duration(expectMinutes) * time.Minute / 2
	return min(max(step, MinLivenessStep), MaxLivenessStep)
}

func silentTurnRow(c proto.Session) bool {
	return c.TurnError != "" && proto.SilentTurnKind(c.TurnErrorKind) && (c.State == proto.StateUnread || c.State == proto.StateIdle)
}

func upstreamStallRow(c proto.Session) bool {
	return c.TurnError != "" && c.TurnErrorCode == proto.TurnErrorUpstreamUnavailable && (c.State == proto.StateUnread || c.State == proto.StateIdle)
}

// UnlistedStartGrace is how long after a worker session's link its computer not listing it does not count as its end: a
// runtime's session list taken before the start can arrive after it and leave the new session out for a while.
const UnlistedStartGrace = 3 * time.Minute

// UnlistedConfirmAfter is how long passes must keep finding a session missing from its computer's list before it counts
// as gone: one list without it is no proof that nothing runs it.
const UnlistedConfirmAfter = 90 * time.Second

// UnlistedSettled reports whether a session linked at linked (zero: before links were timed) is past its start grace
// at now, so that its computer not listing it can count as its end.
func UnlistedSettled(linked, now time.Time) bool {
	return linked.IsZero() || now.Sub(linked) >= UnlistedStartGrace
}

// UnlistedHeld reports whether an orphan first seen at since, whose agents are gone only because their computer did not
// list them, is still to be confirmed at now rather than reported.
func UnlistedHeld(since, now time.Time) bool {
	return now.Sub(since) < UnlistedConfirmAfter
}

func SampleOf(c proto.Session) LivenessSample { return todorecord.SampleOf(c) }
func SnapshotLiveness(sessions []proto.Session, at time.Time) *LivenessState {
	return todorecord.SnapshotLiveness(sessions, at)
}
