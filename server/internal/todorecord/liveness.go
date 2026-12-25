package todorecord

import (
	"maps"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// LivenessSample records the last observed transcript and heartbeat watermark of one worker session.
type LivenessSample struct {
	Seq          int64     `json:"seq,omitempty"`
	OutputTokens int       `json:"output_tokens,omitempty"`
	ActivityAt   time.Time `json:"activity_at,omitzero"`
}

// LivenessState persists control-plane liveness observations inside Control JSON.
type LivenessState struct {
	Samples    map[string]LivenessSample `json:"samples,omitempty"`
	CheckedAt  time.Time                 `json:"checked_at,omitzero"`
	DeferCount int                       `json:"defer_count,omitempty"`
	FirstDefer time.Time                 `json:"first_defer,omitzero"`
	// Look and LookAt are the samples and time of the supervisor's last look: the baseline taken when it armed the
	// check (SnapshotLiveness). Deferrals carry them unchanged, so a due check can say what moved since (LookDelta).
	Look   map[string]LivenessSample `json:"look,omitempty"`
	LookAt time.Time                 `json:"look_at,omitzero"`
}

// Clone returns a deep copy of LivenessState.
func (l LivenessState) Clone() LivenessState {
	l.Samples, l.Look = maps.Clone(l.Samples), maps.Clone(l.Look)
	return l
}

// SampleOf extracts the transcript sequence, output tokens, and latest heartbeat from a session row.
func SampleOf(c proto.Session) LivenessSample {
	at := c.UpdatedAt
	if c.ActivityAt != nil && c.ActivityAt.After(at) {
		at = *c.ActivityAt
	}
	if !at.IsZero() {
		at = at.UTC()
	}
	return LivenessSample{Seq: c.Rev, OutputTokens: c.OutputTokens, ActivityAt: at}
}

// SnapshotLiveness captures a fresh baseline (DeferCount = 0) when arming a new check deadline.
func SnapshotLiveness(sessions []proto.Session, at time.Time) *LivenessState {
	samples := make(map[string]LivenessSample, len(sessions))
	for _, c := range sessions {
		if c.SessionID == "" {
			continue
		}
		samples[SessionLivenessKey(c)] = SampleOf(c)
	}
	if !at.IsZero() {
		at = at.UTC()
	}
	return &LivenessState{Samples: samples, CheckedAt: at, Look: maps.Clone(samples), LookAt: at}
}

func SessionLivenessKey(c proto.Session) string {
	if c.MachineID != "" {
		return c.MachineID + "/" + c.SessionID
	}
	return c.SessionID
}

// ResetLiveness baselines liveness samples and clears consecutive deferrals when arming a fresh check.
func (c *Control) ResetLiveness(sessions []proto.Session, at time.Time) {
	if len(sessions) == 0 && c.Liveness == nil {
		return
	}
	c.Liveness = SnapshotLiveness(sessions, at)
}
