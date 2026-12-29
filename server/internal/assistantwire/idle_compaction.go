package assistantwire

// WaitForIdleInput marks a system input which the runtime may accept only between turns.
const WaitForIdleInput = "wait_for_idle"

// IdleCompaction carries Main's release time on delivery. The other fields
// remain readable for older peers. Idle release does not request compaction.
type IdleCompaction struct {
	Enabled        bool `json:"enabled"`
	IdleMinutes    int  `json:"idle_minutes"`
	ContextTokens  int  `json:"context_tokens"`
	ReleaseMinutes int  `json:"release_minutes,omitempty"`
	ReleaseTokens  int  `json:"release_tokens,omitempty"`
}

// Missing or invalid release times use the same default on both sides.
const (
	DefaultMainCompactWindow      = 900_000
	DefaultMainIdleCompactTokens  = 680_000
	DefaultMainIdleCompactMinutes = 30

	DefaultReleaseMinutes = 20
	MinReleaseMinutes     = 5
	MaxReleaseMinutes     = 55
	MinReleaseTokens      = 10000
	MaxReleaseTokens      = 10000000
)

// EffectiveReleaseMinutes is the bounded idle interval used by process owners.
func (c IdleCompaction) EffectiveReleaseMinutes() int {
	if c.ReleaseMinutes < MinReleaseMinutes || c.ReleaseMinutes > MaxReleaseMinutes {
		return DefaultReleaseMinutes
	}
	return c.ReleaseMinutes
}
