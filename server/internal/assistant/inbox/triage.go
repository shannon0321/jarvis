package inbox

import (
	"strings"

	"github.com/shannon0321/jarvis/server/internal/connector"
)

// TriageFacts are the source and item details used by deterministic triage.
type TriageFacts struct {
	Kind, Notice, RuleTier    string
	Connector, Extension      bool
	BroadcastOnly, DirectMail bool
}

// RuleTier classifies a message prior to the owner's per-source policy.
func RuleTier(f TriageFacts) string {
	if f.Connector {
		if f.RuleTier != "" {
			return f.RuleTier
		}
		if f.Extension {
			return string(connector.TierFYI)
		}
		return string(connector.TierNoise)
	}
	switch f.Kind {
	case "mention":
		if f.BroadcastOnly {
			return string(connector.TierFYI)
		}
		return string(connector.TierAction)
	case "dm", "doc":
		return string(connector.TierAction)
	case "moment":
		if strings.HasPrefix(f.Notice, "atIn") {
			return string(connector.TierAction)
		}
		return string(connector.TierFYI)
	case "group":
		return string(connector.TierFYI)
	case "mail":
		if f.DirectMail {
			return string(connector.TierFYI)
		}
	}
	return string(connector.TierNoise)
}
