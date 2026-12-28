package todorecord

import (
	"maps"
	"time"

	"github.com/shannon0321/jarvis/server/internal/conversationlog"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// LivenessSample records a worker's revision and heartbeat. Seq is the
// historical JSON name for the revision, which has no unit of entry count.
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

// SampleOf extracts the transcript revision, output tokens, and latest heartbeat from a session row.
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

func livenessSamples(sessions []proto.Session) map[string]LivenessSample {
	samples := make(map[string]LivenessSample, len(sessions))
	for _, c := range sessions {
		if c.SessionID == "" {
			continue
		}
		samples[SessionLivenessKey(c)] = SampleOf(c)
	}
	return samples
}

// SnapshotLiveness captures a combined look and liveness baseline.
func SnapshotLiveness(sessions []proto.Session, at time.Time) *LivenessState {
	samples := livenessSamples(sessions)
	at = at.UTC()
	return &LivenessState{Samples: samples, CheckedAt: at, Look: maps.Clone(samples), LookAt: at}
}

func SessionLivenessKey(c proto.Session) string {
	if c.MachineID != "" {
		return c.MachineID + "/" + c.SessionID
	}
	return c.SessionID
}

// WorkerCount binds an observed entry count to one task assignment.
type WorkerCount struct {
	LinkedAt time.Time                  `json:"linked_at"`
	Count    conversationlog.EntryCount `json:"count"`
}

// CheckLook is the supervisor's baseline, independent of the sampling cadence.
type CheckLook struct {
	At      time.Time                 `json:"at"`
	Samples map[string]LivenessSample `json:"samples,omitempty"`
	Counts  map[string]WorkerCount    `json:"counts,omitempty"`
}

func (c *Control) RecordLook(sessions []proto.Session, at time.Time) {
	c.Look = &CheckLook{At: at.UTC(), Samples: livenessSamples(sessions)}
}

func (c *Control) ResetLiveness(sessions []proto.Session, at time.Time) {
	c.RecordLook(sessions, at)
	if len(sessions) > 0 || c.Liveness != nil {
		c.Liveness = &LivenessState{Samples: maps.Clone(c.Look.Samples), CheckedAt: c.Look.At}
	}
}

// LastCheckLook reads the recorded look, including ledgers persisted before
// the look had its own record. Such ledgers contain no transcript positions.
func (c Control) LastCheckLook() CheckLook {
	switch {
	case c.Look != nil:
		return *c.Look
	case c.Liveness == nil:
		return CheckLook{}
	case !c.Liveness.LookAt.IsZero():
		return CheckLook{At: c.Liveness.LookAt, Samples: c.Liveness.Look}
	default:
		return CheckLook{At: c.Liveness.CheckedAt, Samples: c.Liveness.Samples}
	}
}
