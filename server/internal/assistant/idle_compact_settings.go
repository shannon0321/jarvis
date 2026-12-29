package assistant

import (
	"context"

	"github.com/shannon0321/jarvis/server/internal/assistant/conversation"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
)

const (
	// The main conversation's idle process is let go this long after its last activity (#12008). Unset keeps the
	// node's own 20 minutes.
	defaultIdleReleaseMinutes = assistantwire.DefaultReleaseMinutes
	minIdleReleaseMinutes     = assistantwire.MinReleaseMinutes
	maxIdleReleaseMinutes     = assistantwire.MaxReleaseMinutes
)

func (cfg Settings) idleReleaseMinutes() int {
	return boundedIntOr(cfg.IdleReleaseMinutes, minIdleReleaseMinutes, maxIdleReleaseMinutes, defaultIdleReleaseMinutes)
}

func boundedIntOr(v *int, low, high, fallback int) int {
	if v != nil && *v >= low && *v <= high {
		return *v
	}
	return fallback
}

// idleCompactionPolicy turns off unattended compaction on nodes that still read
// this setting and carries the owner's optional resource release time.
func (s *Service) idleCompactionPolicy(ctx context.Context) assistantwire.IdleCompaction {
	cfg := s.settings(ctx)
	return conversation.IdlePolicy(cfg.IdleReleaseMinutes)
}
