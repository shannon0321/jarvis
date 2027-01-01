package codex

import (
	"context"
	"encoding/json"

	"github.com/shannon0321/jarvis/server/internal/node/harness/codex/speed"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// A missing serviceTier is unknown. Native null means Standard, and older
// Codex versions used "fast" for the tier now advertised as "priority".
func ServiceTier(raw json.RawMessage) string {
	var tier string
	if len(raw) == 0 || json.Unmarshal(raw, &tier) != nil {
		return ""
	}
	switch tier {
	case "":
		return "default"
	case "fast":
		return "priority"
	default:
		return tier
	}
}

func (s *companionSession) refreshTiers() {
	s.row.ServiceTiers = nil
	if tiers := s.models[s.row.Model].Tiers; len(tiers) > 0 {
		s.row.ServiceTiers = append([]proto.ServiceTier{{ID: "default", Name: "Standard"}}, tiers...)
	}
}

// A settings notification received during the call supersedes its acknowledgment.
func (r *Runtime) setSpeed(ctx context.Context, s *companionSession, tier string) (any, error) {
	r.mu.Lock()
	app, thread, revision := s.process, s.row.SourceThreadID, s.tierRevision
	allowed := app != nil && !s.row.Archived && s.row.Status != proto.StatusOffline && speed.Offered(s.models[s.row.Model].Tiers, tier)
	r.mu.Unlock()
	if !allowed {
		return nil, &rpc.Error{Code: proto.CodeModesUnsupported}
	}
	if err := app.wire.Call(ctx, "thread/settings/update", map[string]string{"threadId": thread, "serviceTier": tier}, nil); err != nil {
		return nil, err
	}
	r.mu.Lock()
	if s.tierRevision == revision {
		s.row.ServiceTier = tier
		r.publishLocked()
	}
	r.unlockAndSend()
	return map[string]bool{"ok": true}, nil
}
