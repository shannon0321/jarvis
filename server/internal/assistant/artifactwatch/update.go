package artifactwatch

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"

	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// Update is one meaningful change of a watched link.
type Update struct {
	// Key names the link and the state it reports: a state told once is never told again.
	Key string
	// Detail is the entry's text for the dispatching conversation.
	Detail string
	// Terminal: the link is merged or closed, and its watch ends.
	Terminal bool
}

// Observe is the Update a new sample of the link at url makes; false when the sample reports no state (the program
// failed or printed something else), which is no change of the link.
func Observe(url string, sample proto.ConditionSample) (Update, bool) {
	s, ok := Read(sample)
	if !ok {
		return Update{}, false
	}
	raw, _ := json.Marshal(s)
	sum := sha256.Sum256(raw)
	return Update{
		Key:      "delivery@" + url + "@" + hex.EncodeToString(sum[:8]),
		Detail:   prompts.RenderDeliveryUpdate(prompts.DeliveryUpdate{URL: url, State: s.State, Review: s.Review, Checks: s.Checks, Head: s.Head}),
		Terminal: s.Terminal(),
	}, true
}
